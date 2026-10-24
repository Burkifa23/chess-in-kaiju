# Testing Chess in Kaiju

Everything here runs with the plain Go toolchain from the repo root. No GPU,
no Kaiju and no running server are needed. The project was built test-first:
every behaviour below had a failing test before it had code.

## Quick reference

| command | what it proves | time |
|---------|----------------|------|
| `go test -short ./...` | everything except the long load test and deepest perft | ~2 s |
| `go test ./...` | the full suite, including full-depth perft and the 5,000-room load test | ~2 min |
| `go test -race -short ./...` | the same as `-short`, with Go's race detector watching every goroutine interaction (needs `gcc`, see [BUILD.md](BUILD.md)) | ~1 min |
| `go test -run XXX -fuzz FuzzFEN -fuzztime 60s ./internal/engine/` | random FEN strings never crash the parser or move generator | 60 s |
| `go test -run XXX -fuzz FuzzCBORDecode -fuzztime 60s ./internal/network/` | random bytes on the CBOR WebSocket never crash the decoder | 60 s |
| `go test -run XXX -bench . -benchmem ./internal/engine/...` | move generation and AI search allocate nothing | ~5 s |

`go vet ./...` should also be clean.

## What each test layer covers

### Engine: `internal/engine`

- **Perft** (`TestPerft`) is the standard correctness test for chess move generators.
  - It counts every legal move sequence to a fixed depth and compares against
    published numbers from <https://www.chessprogramming.org/Perft_Results>.
  - Five positions, including "Kiwipete", are designed to hit every special rule:
    castling through check, en passant pins, promotions with capture.
  - One wrong rule changes the counts, usually by thousands.
  - `-short` skips the depths above 500k nodes.
- **Make/unmake** (`TestMakeUnmakeRestores`) plays every move three plies deep and checks two things:
  - Unmaking restores the position bit-for-bit.
  - The incremental Zobrist hash always equals a from-scratch hash.

  Threefold repetition relies on that hash.
- **FEN** tests round-trips and rejects broken or illegal positions:
  - 7 ranks, two pieces on one square, pawns on the back rank
  - the side not to move in check
  - castling rights with no rook
  - impossible en passant squares

  `FuzzFEN` also runs perft depth 2 on every accepted position, so any accepted FEN is safe to search.
- **Zero allocation**: `TestGenerateLegalNoAlloc` and `BenchmarkPerft4Kiwipete` (0 allocs/op).
- **SAN** (`TestSAN`), the notation PGN files use. It covers castling, captures and en passant,
  promotion and underpromotion, check `+` and mate `#`, and all three kinds of disambiguation
  (`Nab3`, `N1b3`, `Nc3d5`).

### AI: `internal/engine/ai`

- It finds mate in one, and mate in two. For mate in two, the test checks that every defence still loses.
- It takes a hanging queen.
- **Repetition awareness**: a losing side steers into a draw by repetition using
  the game history. A mutation check confirmed that this test fails if repetition detection is removed.
- **Cancellation**: a 50 ms deadline stops a depth-64 search promptly. The search still
  returns a legal move and leaves the position untouched.
- **Zero allocation**: `TestSearchNoAlloc` asserts 0 heap allocations for a full search with a warm `Searcher`.
  This is the PRD's "noalloc hot path".
- **Analysis**:
  - the best move, mate distance and principal variation for mate in one;
  - scores signed for the side to move;
  - "being mated" reported as a negative mate.
- **Search slots**: concurrency never exceeds one search per CPU, and a cancelled wait gives up without running.
- **Evaluation terms** (`TestEvalTerms`): doubled, isolated and passed pawns, mobility, pawn shield,
  king attackers and the bishop pair are each checked on a pair of positions that differ only in that feature.
  Tapering is checked by king placement: centralised in a pawn ending, castled in the middlegame.
  The evaluation is colour-symmetric on the perft positions. Each term was mutation-checked: zeroing it fails the test.
- **Search features**:
  - mate scores survive TT hits at a different ply. A warm TT from one ply deeper would otherwise report mate in 1 for a mate in 2;
  - null move plus LMR reach depth 8 on kiwipete in under 1.8M nodes. That is 1.18M measured;
    disabling either one gives 3.7M or 2.6M;
  - null move is refused in king-and-pawn endings;
  - a pooled Searcher returns no move for a mated or stalemated position, never one left over from an earlier search.
- **Opening book**: every embedded line is legal, picks are weighted, and positions outside the book get no move.
- **Levels**: stronger levels never think less or blunder more. Level 5 always takes a hanging queen.
  Level 1 misses it sometimes but not always (30-57 of 60). Noise varies the move, and levels play from the book.
- **AnalyzeMulti**: distinct lines, best first, mate first, capped at the number of legal moves.

### Strength: `cmd/selfplay`

`cmd/selfplay/internal/oldengine` is the milestone-2 engine (commit 3c0be41), copied unchanged.

- `go run ./cmd/selfplay -games 60 -movetime 100ms` plays the current engine against it.
  It uses 30 book openings, each played once per colour. The command exits non-zero unless
  the new engine scores over 60%. Two runs of 60: **+58 =1 -1 (97.5%)** and **+56 =1 -3 (94.2%)**, so +114 =2 -4 over 120 games (95.8%).
- The same command runs a 59-position Win At Chess subset (`tactics.epd`, transcribed and legality-checked)
  at 10 ms per position. **New 50/59, old 43-44/59.** At 50 ms both near the suite's ceiling (53 vs 52).
  Under `-race` the test only requires no regression: both engines slow ~10x and the gap narrows (29-31 vs 25).
- `go test ./cmd/selfplay/` checks the suite and openings parse, adjudication (mate, threefold),
  that the new engine solves more tactics than the old, and that it wins a 10-game match.
- Perft speed (`BenchmarkPerft4Kiwipete`): before magics and the pin-aware legality filter 122 ms, after 32 ms (3.8x).
  Re-measured interleaved on a loaded machine: 152 ms vs 42 ms (3.6x).

### Rooms: `internal/match`

Each test drives a real `Room` goroutine through its public `Do` API:
- checkmate, stalemate, insufficient material
- threefold repetition (knight shuffle), the 50-move rule
- flag fall, plus flag fall against a bare king, which is a draw
- the Fischer increment, and the delay: a move inside the delay is free, a slow move pays only the excess,
  and the flag falls after remaining + delay
- resign, and draw offer/accept, including that you cannot accept your own offer
- reconnect: re-joining a seat gets the full state
- a stale connection's `Leave` cannot detach a newer one
- an AI reply, and an AI-vs-AI game playing to completion
- cancellation
- observers (`observer_test.go`):
  - start, move and end are seen in order;
  - a veto rejects a move and costs no clock time;
  - AI moves are not vetoed;
  - `Multi` lets the first veto win.
- **restoring a game**: replayed moves give the same position and clocks, and the
  replayed history still counts toward threefold repetition. A restored game that
  was already over (mate before its `end` record) ends at once.

### Plugins and persistence: `internal/plugin`, `internal/store`

- **Plugins.** Registration and enable-by-name, unknown names, factory errors, and duplicate names.
  A panicking plugin is logged and skipped, and the plugins after it still run.
  - `gamelog` writes correct PGN, including a custom start position (`1... Rxd1+`).
  - `bookonly` allows book moves only while a book line continues the game.
- **Store.** Reopening restores exactly the unfinished games, with their moves, clocks and tokens.
  - Compaction drops finished games.
  - A torn last line from a crash is ignored; a corrupt middle line is an error.
  - Appends after `Close` are dropped safely.
  - 50 concurrent writers lose nothing.
  - The log compacts itself while running, once past its size limit.
  - Move records stay small.
  - A write error is logged at once, not only at `Close`.

### Network: `internal/network`

Real connections over `net.Pipe`, TCP and WebSocket:
- messages both ways, over TCP JSON, WebSocket JSON and WebSocket CBOR
- a cross-origin browser connection is refused; an allowed origin is accepted
- malformed CBOR and oversize WebSocket frames close the connection
- browser-style WebSocket JSON (one object per frame, no newline) works
- a silent peer is dropped by the heartbeat; a peer answering pings is kept
- malformed JSON and 100 KB lines close the connection
- `Close` flushes queued messages first

### End to end: `internal/app`

`sim_test.go` is the **headless simulation harness**. It runs the real server and
the real protocol with scripted clients, and covers:
- a full PvP game to checkmate
- clock timeout over the wire
- **drop and reconnect by token**: the restored FEN is identical, and play continues
- a complete game against the AI with random moves
- draw and resign
- error replies for bad requests
- a rejoining client is told its colour again, before the state
- a plugin veto, through the full server
- **WebSocket**: the scholar's mate, once in JSON and once in CBOR
- **analysis**:
  - a given position, the current game against the AI, and error cases;
  - one request at a time per player;
  - **refused in a game against a person**, even with an explicit `fen`;
  - a server-wide budget: with more requests than capacity, exactly the excess is refused.
- **crash recovery** (`recovery_test.go`):
  1. play a game;
  2. "crash" the server mid-game;
  3. reopen the log and restore into a new server;
  4. reconnect both players with their old tokens.

  The position and clocks are identical, and play continues.
  - A game that can't be restored is skipped, and the others still come back.

### Accounts and ratings: `internal/accounts`, `internal/app`

- **Store.**
  - register and login, including names in any case;
  - wrong password and unknown name both give the same error;
  - name and password rules, duplicate names;
  - salted hashes: two players with the same password store different hashes;
  - reopening keeps the data, and migrations don't re-run.
- **Glicko-2.** The exact worked example from Glickman's paper (1464.06 / 151.52 / 0.05999).
  Also checked: a period with no games only widens RD, and a win, a loss and a draw move the rating symmetrically.
- **Recording.**
  - A rated game updates both players in one transaction, and the callback sees the stored values.
  - Unrated games and games against a guest leave ratings alone; guest-only games are not stored.
  - History is newest first and paged, and the leaderboard lists only players with rated games.
- **Over the wire (`accounts_test.go`):**
  - register and login, including duplicates and wrong passwords;
  - accounts disabled when no database is configured;
  - login rate limiting;
  - rated play needs a login, and the rated and unrated queues stay separate;
  - **a full rated game**: both players get their new rating, the game shows in history,
    its PGN can be fetched, and the leaderboard orders them.
- **The rated queue's window** is unit-tested with an injected clock: it widens on schedule, and the closest pair is matched first.
- **Crash.** A rated game interrupted by a crash finishes rated after the restart, with the players still signed in.

### Deployment: `cmd/loadclient`, `deploy/`

`cmd/loadclient` plays random games against a running server, over TCP, TLS or `wss://`, and prints p50/p99 move round trips.
`internal/loadgen` holds its player logic, shared with the load test, and has its own quick test.

The deploy setup was checked without Docker:
1. The static Linux build cross-compiles.
2. `caddy validate` passes on `deploy/Caddyfile`, using Caddy built with `caddy-l4`.
3. The same setup was run locally (Caddy's internal CA) and played through:
   - TLS TCP: p99 7.7 ms;
   - `wss://`: p99 9.9 ms, with 20 players.

See [deploy/README.md](../deploy/README.md) for the cross-region measurement.

### Load: `TestManyRooms`

`TestManyRooms` is the PRD scalability target: **5,000 concurrent rooms on 4 cores
with under 5% of CPU time in garbage collection.**
- The test re-runs itself as a child process that opens 10,000 real TCP
  connections and plays random legal moves with a 0.5–1.5 s think time.
  This keeps the clients' own garbage out of the server's measurement.
- The parent runs the server exactly as `cmd/kaiju-server` does: `GOMAXPROCS=4`,
  `GOGC=200` (`app.DefaultGCPercent`), and **the crash-recovery log on**, so every move is also written and fsynced.
- It measures across **two whole GC cycles**, about 80 s.

  `runtime/metrics` only refreshes its CPU estimates when a cycle ends. A
  fixed-length window therefore reads stale numbers, and early versions of this
  test swung between 2% and 20% because of it.
- It reports GC CPU as a share of busy CPU. It subtracts idle mark-worker time,
  which runs only on cores with nothing else to do, as the `runtime/metrics` docs advise.
- It fails if the share is over 5% or not a number.
- **Latency.** Every move is timed from the moment the player sends it to the state that confirms it.
  That round trip covers validation, the room, the broadcast and the network.
  The test fails if the p99 over the window exceeds the PRD's **10 ms locally**.

Typical result on the development machine:

```
move round trip over 610227 samples: p50 0s, p99 511µs
5000 rooms, ~610230 moves in 2m1s, 2 GC cycles: GC = 1.82% of busy CPU
```

The p50 shows as 0 because it is below Windows' ~0.5 ms clock resolution.
Inside a full `go test ./...` the other test packages compete for CPU. The latest such run measured
p50 0.53 ms and p99 7.0 ms, with GC at 0.46%: still under the limit, but with less margin.
For a clean number, run the load test alone, and never two at once: two copies of this test (from
two terminals or sessions) mean 20,000 connections competing for the CPU, and p99 jumps into whole seconds.
After the move to Go 1.26 the measured p99 is about 1-4 ms with the crash log on, against 0.5 ms on Go 1.24's
runtime defaults. That is still well inside the 10 ms target.

The PRD's **50 ms global** target depends on the network path, so loopback can't measure it.
To check it, run the server in one region and this test's client half (the child process,
`LOAD_CLIENT_ADDR=host:port`) in another, and read the reported p99.

With Go's default `GOGC=100` the same load averages about 5%. That is why the
server raises it. The live heap is only ~85 MB, so the cost is a peak heap of about 0.25 GB.

It is skipped under `-short`. Run it alone with:

```powershell
go test -run TestManyRooms -v ./internal/app/
```

### Client logic: `client/kaiju`

The Kaiju rendering code needs a GPU, so everything decidable without one lives
in `logic.go` and `netclient.go` and is tested:
- the square ↔ world-position mapping, for both board orientations
- FEN placement parsing
- the click-to-move selector, including the queen default on promotion
- the reconnect backoff schedule
- the network client:
  - reconnects with its token and answers pings, against a fake server;
  - reports `session_lost` when the server no longer knows the token;
  - drops a silent (half-open) connection;
  - keeps its token in a file, so a restarted client rejoins;
  - saves the new token from `account` (sign-in rotates it) and reconnects with it;
  - dials TLS, against a listener with a throwaway self-signed certificate.
- the menu's AI level (1–5, out-of-range ignored) and the screen choice for the
  login, history and replay views (a running game always wins)
- replay stepping, clamped at both ends, and the hint text with several lines
- the HUD template for every screen, including that every `onclick` names a registered handler
- the GLB reader:
  - reads the real Polycam scan: vertex and index counts, unit normals, the albedo JPEG;
  - computes the right normal for a synthetic triangle;
  - rejects bad files.

The rendering itself (`chess_game.go`) is checked by running the client.
See the manual checklist below.

## Manual client checklist

After `scripts/build-client.ps1` (see [BUILD.md](BUILD.md)):

1. Start the server and the client. The menu shows the time controls and the AI levels.
2. Press **A**:
   - The board and pieces appear, and the scan stands behind the board.
   - Click e2, then e4. The AI answers within a couple of seconds and the clocks tick.
   - Press **H**: one move lights up blue, and the panel shows its evaluation.
3. Close the client window and start it again. You are back in the same game, with the same colour.
4. Start a second client from a *copy* of `bin/client` (each copy keeps its own token), and press **P** in both:
   - One window gets white and the other black.
   - The black window shows the board from black's side.
5. Offer a draw (**D**) in one window. The other window says "draw offered: press Draw to accept". Press **D** there and the game ends agreed.
6. Pick **Beginner**, press **A** and play a few moves: the AI plays noticeably weaker
   than at **Master**. Press **H**: the panel lists the best move and two alternatives.
7. Back in the menu, **Log in / Register**, type a name and password, **Register**:
   the menu shows the name and 1500. Finish a game, then **History**: it is listed.
   Click it and step through it with ← and →.
8. Kill the server mid-game (`taskkill /F /IM kaiju-server.exe`): the panel shows "connection lost, reconnecting...".
   Start it again with the same `-data-dir`. The client reconnects into the same position, with the same clocks.
