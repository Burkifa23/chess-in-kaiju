# Testing Chess in Kaiju

Everything here runs with the plain Go toolchain from the repo root. No GPU,
no Kaiju and no running server are needed. The project was built test-first:
every behaviour below had a failing test before it had code.

## Quick reference

| command | what it proves | time |
|---------|----------------|------|
| `go test -short ./...` | everything except the long load test and deepest perft | ~2 s |
| `go test ./...` | the full suite, including full-depth perft and the 5,000-room load test | ~2 min |
| `go test -race ./...` | the same, plus Go's race detector on every goroutine interaction (needs `gcc`, see [BUILD.md](BUILD.md)) | ~5 min |
| `go test -run XXX -fuzz FuzzFEN -fuzztime 60s ./internal/engine/` | random FEN strings never crash the parser or move generator | 60 s |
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

### AI: `internal/engine/ai`

- It finds mate in one, and mate in two. For mate in two, the test checks that every defence still loses.
- It takes a hanging queen.
- **Repetition awareness**: a losing side steers into a draw by repetition using
  the game history. A mutation check confirmed that this test fails if repetition detection is removed.
- **Cancellation**: a 50 ms deadline stops a depth-64 search promptly. The search still
  returns a legal move and leaves the position untouched.
- **Zero allocation**: `TestSearchNoAlloc` asserts 0 heap allocations for a full search with a warm `Searcher`.
  This is the PRD's "noalloc hot path".

### Rooms: `internal/match`

Each test drives a real `Room` goroutine through its public `Do` API:
- checkmate, stalemate, insufficient material
- threefold repetition (knight shuffle), the 50-move rule
- flag fall, plus flag fall against a bare king, which is a draw
- the Fischer increment
- resign, and draw offer/accept, including that you cannot accept your own offer
- reconnect: re-joining a seat gets the full state
- a stale connection's `Leave` cannot detach a newer one
- an AI reply, and an AI-vs-AI game playing to completion
- cancellation

### Network: `internal/network`

Real connections over `net.Pipe` / TCP:
- messages both ways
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

### Load: `TestManyRooms`

`TestManyRooms` is the PRD scalability target: **5,000 concurrent rooms on 4 cores
with under 5% of CPU time in garbage collection.**
- The test re-runs itself as a child process that opens 10,000 real TCP
  connections and plays random legal moves with a 0.5–1.5 s think time.
  This keeps the clients' own garbage out of the server's measurement.
- The parent runs the server exactly as `cmd/kaiju-server` does: `GOMAXPROCS=4`
  and `GOGC=200`, which is `app.DefaultGCPercent`.
- It measures across **two whole GC cycles**, about 80 s.

  `runtime/metrics` only refreshes its CPU estimates when a cycle ends. A
  fixed-length window therefore reads stale numbers, and early versions of this
  test swung between 2% and 20% because of it.
- It reports GC CPU as a share of busy CPU. It subtracts idle mark-worker time,
  which runs only on cores with nothing else to do, as the `runtime/metrics` docs advise.
- It fails if the share is over 5% or not a number.

Typical result on the development machine:

```
5000 rooms, ~400000 moves in 1m20s, 2 GC cycles: GC = 2-3% of busy CPU
```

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
- the network client reconnecting with its token and answering pings, against a fake server

The rendering itself (`chess_game.go`) is checked by running the client.
See the manual checklist below.

## Manual client checklist

After `scripts/build-client.ps1` (see [BUILD.md](BUILD.md)):

1. Start the server and the client. The title shows "press A to play the AI...".
2. Press **A**:
   - The board and pieces appear, and the scan stands beside the board.
   - Click e2, then e4. The AI answers within a couple of seconds and the clocks tick.
3. Start a second client and press **P** in both:
   - One window gets white and the other black.
   - The black window shows the board from black's side.
4. Offer a draw (**D**) in one window. The other's title says "draw offered". Press **D** there and the game ends agreed.
5. Stop the server mid-game: the title shows "connection lost". Start it again:
   the client reconnects and the title says the server lost the game. Press **A** or **P** to start a new one. Games are in memory only; see ARCHITECTURE.md.
