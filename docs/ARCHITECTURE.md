# Architecture

## Packages

Dependencies only point downward:

```
cmd/kaiju-server        main: flags and signal handling around server.Run
server                  listeners, plugins, crash log; also run inside the desktop client
  └─ internal/app       sessions (reconnect tokens), matchmaking, analysis, room lifecycle, restore
       ├─ internal/network   TCP and WebSocket transports, JSON and CBOR codecs, heartbeat
       ├─ internal/store     append-only crash-recovery log
       ├─ internal/accounts  players, Glicko-2 ratings, finished games (SQLite)
       ├─ internal/plugin    compiled-in hooks (gamelog, bookonly)
       └─ internal/match     one Room goroutine per game: turns, clocks, draw rules, AI seat, observer hooks
            └─ internal/engine/ai   alpha-beta search, analysis, the shared search-slot pool
                 └─ internal/engine  bitboards, move generation, FEN, SAN, Zobrist hashing

client/kaiju            desktop client, compiled inside the Kaiju engine tree
```

- **`internal/engine`** is pure rules. It imports only the standard library's `math/bits`,
  `strings`, `strconv` and `errors`: no networking, goroutines or I/O.
  - The position is twelve `uint64` bitboards: one per colour and piece type.
  - Move generation writes into a fixed `MoveList` array, so it never allocates.
  - Sliders use magic bitboards; the magics are searched at init with a fixed seed.
  - Legality is "generate pseudo-legal, then make/unmake only the moves that could expose
    the king": king moves, en passant, pinned pieces, or any move while in check.
  - `GenerateCaptures` yields only captures and promotions, for quiescence.
  - `SAN` renders standard algebraic notation (`Nbd7`, `exd6`, `O-O`, `e8=Q+`) for PGN.
- **`internal/engine/ai`** does the search:
  - negamax alpha-beta with iterative deepening, aspiration windows and principal variation search
  - null-move pruning (off in king-and-pawn endings) and late-move reductions (never at the root)
  - quiescence search on captures
  - a transposition table storing mate scores relative to the node, MVV-LVA, killer and history ordering

  Evaluation is tapered between middlegame and endgame (PeSTO tables), plus pawn structure,
  mobility, king safety and the bishop pair.
  - `Search` returns a move.
  - `Analyze` also returns the score, mate distance, depth and principal variation;
    `AnalyzeMulti` returns the n best lines.
  - `SearchLevel` plays at a difficulty `LevelOf(1..5)`: a depth cap, a think time, score noise
    and a chance of a random move at the low levels. It plays from the embedded opening book
    (`book.txt`) first. Not yet wired into the protocol.

  `cmd/selfplay` plays this engine against the milestone-2 engine, vendored unchanged in
  `cmd/selfplay/internal/oldengine`, and runs both on a tactics suite.

  A `Searcher` owns all its buffers. **Every search in the process goes through
  `ai.WithSlot`**, which allows one search per CPU and lends a pooled `Searcher`
  (about 6 MB). AI games and analysis requests share that limit.
- **`internal/match`** has no locks. Each `Room` is one goroutine selecting on four channels:
  - player actions (`Do`)
  - the flag timer for the side to move
  - the AI's result
  - its context

  It sends a full `State` snapshot after every change, so a client that missed a
  message, or reconnects, needs only the latest one.
- **`internal/network`** knows nothing about chess beyond the message shape.
- **`internal/app`** maps tokens to sessions under one mutex.
  - Sessions outlive connections, which is what makes reconnect work.
  - Connecting again with the same token takes over the session and closes the older connection.
  - If the server no longer knows a token, `welcome` carries a new one and the client starts fresh.

## Observers: the seam for plugins and persistence

A room reports its life to a `match.Observer`. It is called synchronously from the
room's own goroutine, so a single observer shared by many rooms is called concurrently:

```go
type Observer interface {
	Started(g GameView)                    // a new game (not a restored one)
	Validate(g GameView, uci string) error // before a human move; an error rejects it
	Moved(g GameView)                      // after every move, with the new clocks
	Ended(g GameView)                      // game over (not on server shutdown)
}
```

`GameView` holds the game id, its config (time control, AI seats, player tokens),
the moves so far, and the current state.

`match.Multi` chains observers; the first veto wins. The server chains plugins first, then the crash log.
- A plugin can therefore veto a move before anything is logged.
- A vetoed move costs no clock time and comes back to the player as the state's `err`.
- AI moves are never validated, because a veto would stall the game.

## Plugins

A plugin is a Go package that registers itself in `init()`, the way `database/sql` drivers do.
`cmd/kaiju-server` imports it, and `-plugins name:arg,...` turns it on.
Plugins are compiled in: no scripting runtime, and nothing loaded at run time.

```go
package myplugin

import (
	"log/slog"

	"chessinkaiju/internal/match"
	"chessinkaiju/internal/plugin"
)

func init() {
	plugin.Register("announce", func(arg string) (match.Observer, error) {
		return announcer{}, nil
	})
}

type announcer struct{ match.NopObserver } // embed: implement only the hooks you need

func (announcer) Ended(g match.GameView) {
	slog.Info("game over", "id", g.ID, "result", g.State.Result, "moves", len(g.Moves))
}
```

To use it:
1. Add `_ "chessinkaiju/internal/plugin/myplugin"` to the imports in `server/server.go`.
2. Run with `-plugins announce`.

Every hook is wrapped. A plugin that panics is logged and skipped, and a panicking
`Validate` allows the move: one broken plugin never stops a game.

Things a plugin author should know:
- **Hooks run inside the room's goroutine.** A slow hook delays that game.
  A slow `Validate` also spends the mover's clock, because it runs before the move is charged.
  Hand slow work, such as network calls, to your own goroutine.
- **`GameView.Moves` is the full move list.** `GameView.Config.Moves` is only the prefix a restored game was replayed from.
- **`GameView.Config.Seats` holds the players' session tokens**, which act as passwords for a seat.
  Plugins are compiled in and trusted, but never log or export them.

Two plugins ship:

| name | arg | what it does |
|------|-----|--------------|
| `gamelog` | directory | writes `<game id>.pgn` for every finished game (observe-only) |
| `bookonly` | book file | while a game is still inside the opening book, rejects moves that leave it (a veto example). The book file has one opening per line, as space-separated UCI moves; `#` starts a comment |

## Crash recovery

`-data-dir` (default `./data`) holds `games.wal`, an append-only log with one JSON record per line:

```
{"k":"start","id":"…","fen":"…","tc":[300000,3000,0],"ai":[false,true],"seats":["<token>",""]}
{"k":"move","id":"…","uci":"e2e4","w":299000,"b":300000}
{"k":"end","id":"…"}
```

`tc` is base, increment and delay in ms. `w`/`b` are both clocks after the move.

- **Writing.** `store.Log` is an observer. A single writer goroutine takes whatever
  records are queued, writes them, and calls `fsync` once.
  - Records that arrive during an `fsync` go out together in the next batch (group commit).
  - A room never waits for the disk unless 4,096 records are already queued.
  - A crash can lose only records not yet synced: well under a second of moves.
- **Staying small.** The writer also keeps the unfinished games in memory.
  When the file passes 64 MB (`store.DefaultLimit`), it rewrites the file down to just those games.
  It uses the same atomic temp-file-and-rename as startup. If the live games alone are large, it waits until the file doubles.
  A server running for weeks therefore keeps a log about the size of its live games, and restarts quickly.
- If writing fails (disk full, file locked), the first error is logged at once.
  Games after that point may not survive a crash.
- **Recovering.** At startup the server:
  1. replays the log, streaming it line by line. A torn last line from a crash mid-write is ignored; a broken line anywhere else is an error.
  2. keeps every game without an `end` record;
  3. rewrites the log with only those games: a temp file, `fsync`, then `rename`.
     The rename is the atomic step, so a crash during recovery leaves either the old log or the new one.
  4. restores the rooms with their moves and clocks. Downtime is not charged.
     A game whose last move had already ended it (the crash came before its `end` record) is finished, not resumed.
     A game that can't be restored is logged and skipped; it doesn't block the others.
  5. re-creates sessions under their old tokens. Players reconnect into their games as usual.
- A move reaches players as soon as it is queued for the log, before the `fsync`.
  So a crash can lose a move that the players already saw. The game then resumes one move earlier.
- On a clean shutdown (Ctrl+C), running games are *not* ended. They are kept for the next start.
- The ports are bound before the log is opened. A second server started by mistake on the same ports
  therefore fails before it can touch the log. Don't point two servers at one `-data-dir`.
- **`games.wal` contains session tokens**, which act as passwords for a seat.
  - On Linux and macOS it is created owner-only (0600).
  - On Windows it inherits the folder's permissions, so keep `-data-dir` somewhere private.
  - Don't keep it in a synced folder such as OneDrive.
  - `data/` is in `.gitignore`.

## Protocol

Communication works over two transports, carrying the same messages:
- **TCP**, default port 7777: one JSON object per line.
- **WebSocket** at `ws://host:7778/ws`. The subprotocol picks the encoding:
  - `chess.json`: text frames, one JSON object per frame; a trailing newline is optional (the default);
  - `chess.cbor`: binary frames, one [CBOR](https://cbor.io) item per message, with the same field names.

  Browsers may connect only from the server's own host, or from hosts listed in `-ws-origins`.

Every message has its kind in `"t"`.

**Client → server**

| t | fields | meaning |
|---|--------|---------|
| `hello` | `token?` | must be first. With a known token you rejoin your game |
| `queue` | `mode`: `"ai"` \| `"pvp"`, `tc`: `"5+3"` or `"5+0d3"` | start a game. `tc` = minutes + increment seconds, with an optional `d` + delay seconds (0 < minutes ≤ 180; increment and delay 0–60). Refused while already queued or playing |
| `move` | `uci`: `"e2e4"`, `"e7e8q"` | make a move |
| `resign` | | |
| `draw_offer` | | the offer stands until the opponent moves or accepts. Offering while the opponent's offer is pending agrees the draw |
| `draw_accept` | | accept the opponent's offer |
| `analyze` | `fen?`, `ms?`, `multipv?` | ask the AI about a position: the given `fen`, or your current game. `ms` is the think time (default 1000, at most 2000). `multipv` asks for that many best lines (at most 8). Refused during a game against a person, whatever `fen` is sent. One request at a time per player. At most a quarter of the CPUs analyse at once server-wide; beyond that the reply is `error` "analysis busy". This keeps hints from starving AI games, whose clocks are running |
| `register` / `login` | `name`, `password` | create an account or sign in. The reply carries a **new token** for the session: the guest token stops working, so whoever held it doesn't get the account. Refused while queued or playing. Names are 3–20 of `A-Z a-z 0-9 _`, unique ignoring case; passwords need 8+ characters. Rate limits: five attempts, then one per 10 s, per player address (behind a proxy, see `-trusted-proxies`); per name, only *failed* attempts count, so nobody can lock a player out of their own password |
| `queue` with `level` | `level`: 1–5 | with mode `ai` only: the AI's strength, from 1 (beginner: shallow, noisy, sometimes picks a weaker move) to 5 (the full engine). Without it the AI searches to the server's `-ai-depth`. The level survives a server restart |
| `queue` with `rated: true` | | rated player-vs-player game; needs a login. Pairs by rating: each player accepts ±100, widening by 50 every 5 s of waiting, and a pair needs both to accept. An account can't play itself, or be queued or playing in two sessions at once |
| `history` | `name?`, `page?` | finished games of a player (yourself if no name), 20 per page, newest first |
| `game` | `game_id` | one finished game: PGN, names, start position and moves |
| `leaderboard` | `page?` | players who have played rated games, best first, 20 per page |
| `live` | | games in progress on this server (at most 50), for spectators |
| `watch` | `game_id` | spectate a game from `live`: you get `watching`, then every `state` of that game (with no `legal` moves) until it ends or you `unwatch`. Refused while you are queued or playing; queueing stops it. A reconnect stops it, so send `watch` again. No `analyze` while watching a live game, since a spectator could pass hints to a player |
| `unwatch` | | stop spectating |
| `pong` | | reply to `ping` |

**Server → client**

| t | fields | meaning |
|---|--------|---------|
| `welcome` | `token`, `name?`, `rating?` | keep the token to reconnect. `name` and `rating` are set when the token belongs to a signed-in session |
| `queued` | | waiting for an opponent |
| `start` | `color`: `"white"` \| `"black"` | game found. It is also sent when you rejoin a game, before its state |
| `state` | see below | full snapshot after every change |
| `analysis` | `uci`, `score_cp`, `mate`, `depth`, `pv` | the answer to `analyze`. The best move is in `uci`. `score_cp` is in centipawns for the side to move. `mate` > 0 means the side to move mates in that many moves, and < 0 means it is mated. `pv` is the expected line. With `multipv` > 1, `lines` holds `[{uci, score_cp, mate, pv}]`, best first, and the top-level fields repeat the best line |
| `ping` | | answer with `pong`, or be dropped after 15 s of silence |
| `account` | `token`, `name`, `rating` | signed in. Keep the new token: it replaces the old one |
| `rating` | `name`, `rating` | your new rating after a rated game |
| `history` | `games`: `[{id, white, black, tc, result, termination, rated, ended}]` | |
| `game` | `game_id`, `pgn`, `white`, `black`, `fen`, `moves`, `fens`, `result` | `moves` are UCI from `fen`. `fens` is the position after each ply (`fens[0]` is the start), so a replay just steps through it. Names are `""` for guests and the AI |
| `leaderboard` | `players`: `[{name, rating, rd}]` | |
| `live` | `games`: `[{id, white, black, tc, rated}]` | names are account names, `"guest"` or `"AI"` |
| `watching` | `game_id`, `white`, `black`, `tc` | you now spectate that game; its `state`s follow |
| `error` | `msg` | request refused. The connection stays open, except after a bad first message |

`state` fields:

| field | meaning |
|-------|---------|
| `fen` | the position |
| `turn` | `0` white, `1` black |
| `white_ms`, `black_ms` | the clocks, read at `at` (unix ms); the client counts down locally between updates |
| `delay_ms` | the per-move delay, if the time control has one |
| `legal` | UCI moves for the side to move |
| `last` | the last move |
| `status` | `playing`, `checkmate`, `stalemate`, `threefold`, `fifty`, `insufficient`, `timeout`, `resign`, `agreed`, `aborted` |
| `result` | `1-0` \| `0-1` \| `1/2-1/2` |
| `draw_offer` | `white` \| `black` |
| `err` | set only on the copy sent to a player whose action was refused |

A malformed message, or one over 64 KB, closes the connection.

## Accounts and ratings

`internal/accounts` keeps everything in one SQLite file. It uses `modernc.org/sqlite`, which is pure Go,
so the server still builds without a C compiler.
- **Schema.** Migrations are plain SQL strings applied in order, and `PRAGMA user_version` records how many have run.
  To change the schema, append a migration; never edit an old one.
- **Passwords** are PBKDF2-SHA256 with 600,000 iterations and a random 16-byte salt per player,
  compared in constant time.
  - Each hash stores its own iteration count, so the cost can be raised later without locking anyone out.
  - A login for an unknown name still computes a hash, so timing doesn't reveal which names exist.
  - At most half the CPUs hash at once, so a login flood can't take the whole machine.
- **Ratings are Glicko-2.** The implementation is checked against the worked example in Glickman's paper.
  New players start at 1500 / RD 350.
  - Each rated game is its own rating period. One consequence: RD doesn't grow while a player is away,
    so a long-idle player's rating looks more certain than it is. Batch games into periods if that matters.
  - Both players' new ratings are computed from each other's *pre-game* ratings,
    and written in the same transaction as the game record.
- **Finished games** are recorded by `accounts.Recorder`, an observer the server chains **before** the crash log.
  So a game is in the database before the log forgets it, and a crash in between can't lose a result.
  Recording the same game twice is a no-op, so a replayed end applies nothing twice.
  - Any game with at least one account is kept, as PGN plus start position and moves.
  - A game with one account in both seats is never rated.
  - A game between two guests is not stored.
  - A "rated" game against a guest is stored unrated.
- **Crashes.** Accounts and the rated flag are in the crash log too, so a rated game interrupted by a crash
  finishes rated after the restart, with its players still signed in.

## Rooms and clocks

- The clock runs from the moment the room starts. On each move:
  1. The time used comes off the mover's clock. With a delay, the first `delay` of the turn is free.
     If the clock reaches zero, the mover has flagged.
  2. The increment is added.
  3. A single `time.Timer` is re-armed for the opponent: remaining time plus the delay.

  There is no per-second ticker. Clients interpolate from `at`.
- On timeout, the side with time left wins unless it has only a bare king or a single minor piece, which is a draw.
  That is the USCF-style rule; FIDE is stricter and awards the win whenever any mate is still possible.
- Threefold repetition compares Zobrist hashes since the last irreversible move. Restored games keep their history.
- Disconnecting does not pause the clock. An abandoned game ends by flag.
- The AI seat:
  1. searches a copy of the position in its own goroutine;
  2. gets a budget of min(remaining/30 + increment, 2 s);
  3. is cancelled through the room's context when the game ends.

  A room waiting for a search slot keeps its clock running, so overload costs the AI time, not the server memory.

## Still open

Each of these is marked with a `ponytail:` comment where it would go.

- **Tuned evaluation weights** (Texel tuning), a pawn hash table, and a larger opening book.
- **Underpromotion** in the client: it always promotes to a queen. The server accepts any promotion.
- **A real in-game HUD.** The window title is the HUD. Also missing: **per-piece scan meshes**.
- **The global latency target** (< 50 ms). Only loopback is measured; see TESTING.md.
