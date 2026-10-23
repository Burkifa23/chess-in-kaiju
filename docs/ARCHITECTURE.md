# Architecture

## Packages

Dependencies only point downward:

```
cmd/kaiju-server        main: flags, listener, signal handling
  └─ internal/app       sessions (reconnect tokens), matchmaking, room lifecycle
       ├─ internal/network   TCP + newline-delimited JSON, heartbeat
       └─ internal/match     one Room goroutine per game: turns, clocks, draw rules, AI seat
            └─ internal/engine/ai   alpha-beta search
                 └─ internal/engine  bitboards, move generation, FEN, Zobrist hashing

client/kaiju            desktop client, compiled inside the Kaiju engine tree
```

- **`internal/engine`** is pure rules. It imports only `math/bits`, `strings`,
  `strconv` and `errors`: no networking, goroutines or I/O.
  - The position is twelve `uint64` bitboards: one per colour and piece type.
  - Move generation writes into a fixed `MoveList` array, so it never allocates.
  - Legality is "generate pseudo-legal, make the move, is my king attacked, unmake".
- **`internal/engine/ai`** does the search:
  - negamax alpha-beta with iterative deepening and principal variation search
  - quiescence search on captures
  - a transposition table, MVV-LVA and killer-move ordering

  Evaluation is material plus piece-square tables. A `Searcher` owns all its buffers;
  rooms borrow them from a `sync.Pool`. The search checks its `context` every 2,048 nodes.
- **`internal/match`** has no locks. Each `Room` is one goroutine selecting on four channels:
  - player actions (`Do`)
  - the flag timer for the side to move
  - the AI's result
  - its context

  It sends a full `State` snapshot after every change, so a client that missed a
  message, or reconnects, needs only the latest one.
- **`internal/network`** knows nothing about chess beyond the message shape.
- **`internal/app`** maps tokens to sessions under one mutex. Sessions outlive
  connections, which is what makes reconnect work. Connecting again with the same
  token takes over the session and closes the older connection. If the server no
  longer knows a token, `welcome` carries a new one and the client starts fresh.

## Protocol

Communication is over TCP, default port 7777. Each message is one JSON object on one line,
and its kind is in `"t"`.

**Client → server**

| t | fields | meaning |
|---|--------|---------|
| `hello` | `token?` | must be first. With a known token you rejoin your game |
| `queue` | `mode`: `"ai"` \| `"pvp"`, `tc`: `"5+3"` | start a game. `tc` = minutes + increment seconds (0 < minutes ≤ 180, increment 0–60). Refused while already queued or playing |
| `move` | `uci`: `"e2e4"`, `"e7e8q"` | make a move |
| `resign` | | |
| `draw_offer` | | offer stands until the opponent moves or accepts. Offering while the opponent's offer is pending agrees the draw |
| `draw_accept` | | accept the opponent's offer |
| `pong` | | reply to `ping` |

**Server → client**

| t | fields | meaning |
|---|--------|---------|
| `welcome` | `token` | keep this to reconnect |
| `queued` | | waiting for an opponent |
| `start` | `color`: `"white"` \| `"black"` | game found |
| `state` | see below | full snapshot after every change |
| `ping` | | answer with `pong`, or be dropped after 15 s of silence |
| `error` | `msg` | request refused, connection stays open (except a bad first message) |

`state` fields:

| field | meaning |
|-------|---------|
| `fen` | the position |
| `turn` | `0` white, `1` black |
| `white_ms`, `black_ms` | the clocks, read at `at` (unix ms); the client counts down locally between updates |
| `legal` | UCI moves for the side to move |
| `last` | the last move |
| `status` | `playing`, `checkmate`, `stalemate`, `threefold`, `fifty`, `insufficient`, `timeout`, `resign`, `agreed`, `aborted` |
| `result` | `1-0` \| `0-1` \| `1/2-1/2` |
| `draw_offer` | `white` \| `black` |
| `err` | set only on the copy sent to a player whose action was refused |

Malformed JSON or a line over 64 KB closes the connection.

## Rooms and clocks

- The clock runs from the moment the room starts. On each move:
  1. The elapsed time comes off the mover's clock. If it is at or below zero, the mover flagged.
  2. The increment is added.
  3. A single `time.Timer` is re-armed for the opponent's remaining time.

  There is no per-second ticker. Clients interpolate from `at`.
- On timeout, the side with time left wins unless it has only a bare king or a single minor piece, which is a draw. That is the USCF-style rule; FIDE is stricter and awards the win whenever any mate is still possible.
- Threefold repetition compares Zobrist hashes since the last irreversible move.
- Disconnecting does not pause the clock. An abandoned game ends by flag.
- The AI seat:
  1. searches a copy of the position in its own goroutine;
  2. gets a budget of min(remaining/30 + increment, 2 s);
  3. is cancelled through the room's context when the game ends.

  At most one search per CPU runs at a time across all rooms. Each search holds a ~6 MB `Searcher`.
  A room waiting for a slot keeps its clock running, so overload costs the AI time, not the server memory.

## Not built yet

Each of these is marked with a `ponytail:` comment where it would go.

- **Crash-recovery persistence.** Games live in memory, and a server restart ends them.
- **Plugin runtime** (`internal/plugin`).
- **WebSocket transport.** Add it when a browser client exists. Native TCP covers the desktop client.
- **CBOR/binary encoding.** JSON is not a bottleneck at 5,000 rooms; see TESTING.md.
- **Magic bitboards**, a captures-only generator for quiescence, and a richer evaluation.
- **Underpromotion** in the client (it always promotes to a queen; the server accepts any promotion).
- **A real in-game HUD** (the window title is the HUD) and **per-piece scan meshes**.
