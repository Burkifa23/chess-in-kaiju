# Building Chess in Kaiju

This guide assumes you have never built a Go program or a Kaiju game before.
It has two parts, and you can stop after the first one:

1. **The server.** This is pure Go with no C compiler, so it builds on almost any machine in under a minute.
2. **The desktop client.** It is built on the [Kaiju Engine](https://github.com/KaijuEngine/kaiju)
   and needs a newer Go, a C compiler and Vulkan.

All commands are for **Windows PowerShell**, run from the repository root unless a
step says otherwise. Linux and macOS work the same way; the differences are noted in the
Kaiju docs at `third_party/kaiju/docs/engine/build_from_source.md`.

---

## 0. Get the code

```powershell
git clone --recurse-submodules <this-repo-url> chess
cd chess
```

`--recurse-submodules` matters. It downloads two things:
- `third_party/kaiju`, the engine, pinned to the exact commit this project was built against
- Kaiju's own `src/libs` submodule, its prebuilt C libraries

If you already cloned without it, run:

```powershell
git submodule update --init --recursive
```

---

## 1. The server

### Prerequisite: Go 1.24 or newer

```powershell
go version          # expect: go version go1.24.x windows/amd64 (or newer)
```

If that fails, install Go from <https://go.dev/dl/>. On Windows, pick the
**windows-amd64 .msi**, not the 386 one. Then open a new terminal.

### Build and run

```powershell
go build -o bin/kaiju-server.exe ./cmd/kaiju-server
./bin/kaiju-server.exe              # listens on :7777
```

You should see:

```
2026/10/23 23:19:43 INFO kaiju-server listening addr=[::]:7777
```

Flags:

| flag        | default | meaning                                                  |
|-------------|---------|----------------------------------------------------------|
| `-addr`     | `:7777` | TCP address to listen on (`127.0.0.1:7777` = local only) |
| `-ai-depth` | `6`     | maximum AI search depth; the AI also respects its clock  |
| `-gogc`     | `200`   | Go GC target; see `app.DefaultGCPercent` and TESTING.md   |

Stop the server with **Ctrl+C**. Games are kept in memory only, so running games end and clients see the connection drop. After a restart, clients reconnect automatically and can start new games.

### Talk to it without the client (optional)

The protocol is one JSON object per line, so a few lines of any language can
play. This Python snippet starts a game against the AI and plays 1.e4:

```python
import socket, json
s = socket.create_connection(("127.0.0.1", 7777)); f = s.makefile("rw")
def send(m): f.write(json.dumps(m) + "\n"); f.flush()
def recv():
    while True:
        m = json.loads(f.readline())
        if m["t"] != "ping": return m
send({"t": "hello"});                          print(recv())   # welcome + token
send({"t": "queue", "mode": "ai", "tc": "5+3"}); print(recv())  # start
print(recv()["fen"])                                           # first state
send({"t": "move", "uci": "e2e4"}); recv(); print(recv()["last"])  # the AI's reply
```

[ARCHITECTURE.md](ARCHITECTURE.md) lists every message.

---

## 2. The Kaiju desktop client

### Why it is built differently

Most Go libraries are imported. Kaiju is the other way round: **a Kaiju game is
Go code that lives inside Kaiju's own `src/` folder**, which is one Go module
named `kaijuengine.com`. Kaiju's `src/main.test.go` is a demo game, and it is
what you get if you build Kaiju unmodified.

So our client in `client/kaiju/` is not built in place.
`scripts/build-client.ps1` builds it in four steps:

1. It checks the prerequisites below.
2. It copies `chess_game.go`, `logic.go` and `netclient.go` into `third_party/kaiju/src/`.
   They are prefixed `chess_` so nothing of Kaiju's is overwritten.
3. It moves Kaiju's demo `main.test.go` aside, because the demo also defines `getGame()`.
   Then it runs `go build -tags kaiju` inside `third_party/kaiju/src`.
4. It puts everything back, so the submodule is left exactly as it was.

It then assembles `bin/client/`:
- `chess-kaiju.exe`
- `game_content/`, holding Kaiju's stock shaders and materials plus our board scan, saved as `board_scan.glb`

The `kaiju` build tag is what makes this work. `client/kaiju/chess_game.go`
only compiles with that tag. Without it, a tiny `stub.go` supplies `main()`,
so `go test ./...` in this repo can still test the client's logic without
Kaiju or a GPU.

### Prerequisites

Check each one in a new terminal:

| need                  | check                     | expected                       | get it |
|-----------------------|---------------------------|--------------------------------|--------|
| Go **1.26+**, 64-bit  | `go version`              | `go1.26` or newer              | <https://go.dev/dl/>, the windows-amd64 .msi |
|                       | `go env GOARCH`           | `amd64`                        | |
| C compiler (for cgo)  | `gcc --version`           | prints a version               | mingw64, see below |
| Vulkan                | `vulkaninfo --summary`    | lists your GPU                 | GPU driver / [Vulkan SDK](https://vulkan.lunarg.com/sdk/home) |
| DirectX runtime       | (only if you see `XINPUT1_3.dll` errors) | | [DirectX End-User Runtime](https://www.microsoft.com/en-us/download/details.aspx?id=35) |

**Installing mingw64.** Kaiju's author uses
`x86_64-15.2.0-release-win32-seh-msvcrt-rt_v13-rev0.7z` from
<https://github.com/niXman/mingw-builds-binaries/releases>.
1. Extract it to `C:\mingw64`.
2. Add `C:\mingw64\bin` to your PATH: Start → "Edit the system environment variables"
   → Environment Variables → Path → New.
3. Open a new terminal and run `gcc --version`.

Having mingw also turns on Go's race detector for the server tests (`go test -race`),
which needs cgo too.

### Build

```powershell
powershell -ExecutionPolicy Bypass -File scripts/build-client.ps1
```

On success the script prints `Built ...\bin\client\chess-kaiju.exe`. The first build
compiles the whole engine and takes a few minutes; later builds are cached.

### Run

Start the server first (part 1). Then:

```powershell
cd bin/client
./chess-kaiju.exe
```

Run it from `bin/client`, because Kaiju looks for `game_content/` relative to the current folder.

| key / mouse      | action                                    |
|------------------|-------------------------------------------|
| **A**            | play against the AI (you are white)       |
| **P**            | join the queue for a human opponent       |
| click, click     | select one of your pieces, then a green target square |
| **D**            | offer a draw, or accept the opponent's offer |
| **R**            | resign                                    |

The window title is the HUD: clocks, whose move it is, and messages.

Environment variables:

| variable           | default          | meaning                    |
|--------------------|------------------|----------------------------|
| `KAIJU_CHESS_ADDR` | `127.0.0.1:7777` | server to connect to       |
| `KAIJU_CHESS_TC`   | `5+3`            | time control for new games: minutes+increment seconds |

To play two humans on one machine:
1. Open two terminals in `bin/client` and run `./chess-kaiju.exe` in each.
2. Press **P** in both windows.

To test reconnection, close one window mid-game and start it again.
You will be offered a fresh session: a restarted client doesn't remember its token,
so this is not a reconnect. The reconnect path is the network dropping while the
client keeps running. Then the client retries automatically (0.5 s, 1 s, 2 s, … up to 8 s)
and the server restores the game.

### The board scan

`source/Polycam auto shoot .glb` is a photogrammetry scan of a real wooden set.
The board and all 32 pieces are fused into one mesh, so the pieces cannot move
independently. The client therefore shows the scan as **static scenery beside
the play board**, and plays on a generated 8×8 board with simple pieces.
Its placement is set by the `scan*` constants at the top of `client/kaiju/chess_game.go`.
If it appears in the wrong place or at the wrong size, tune those.

If someone later splits the scan into per-piece meshes in Blender, swap them in
for the `pieceShapes` table in the same file.

### Troubleshooting

| symptom | cause / fix |
|---------|-------------|
| `Kaiju checkout missing` | `git submodule update --init --recursive` |
| `Kaiju needs Go 1.26 or newer` | install a newer Go; open a new terminal so PATH updates |
| `gcc not found` / `cgo: C compiler "gcc" not found` | mingw64 `bin` not on PATH |
| `cannot find -l...` or missing `.a` files while linking | Kaiju's `src/libs` submodule is empty: `git submodule update --init --recursive` |
| `libstdc++-6.dll was not found` when starting the exe | mingw64 `bin` not on PATH (the exe needs its runtime DLLs) |
| `XINPUT1_3.dll was not found` | install the DirectX End-User Runtime (link above) |
| `basic material missing` panic | you ran the exe from the wrong folder; `cd bin/client` first |
| title says `connection lost, reconnecting...` | server not running, or `KAIJU_CHESS_ADDR` is wrong |
| clicks select the wrong square (mirrored top-to-bottom) | the client passes `Mouse.Position()` to `TryPlaneHit` as Kaiju's editor does (see `input()` in `chess_game.go`); if your platform differs, flip Y there: `pos := mouse.Position(); pos.SetY(float32(g.host.Window.Height()) - pos.Y())` and pass `pos` |
| `go: go.mod requires go >= 1.26` while building the server | you are inside `third_party/kaiju`; build the server from the repo root |
