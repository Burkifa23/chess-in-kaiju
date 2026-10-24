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

### Prerequisite: Go 1.26 or newer

```powershell
go version          # expect: go version go1.26.x windows/amd64 (or newer)
```

If that fails, install Go from <https://go.dev/dl/>. On Windows, pick the
**windows-amd64 .msi**, not the 386 one. Then open a new terminal.

### Build and run

```powershell
go build -o bin/kaiju-server.exe ./cmd/kaiju-server
./bin/kaiju-server.exe              # TCP on :7777, WebSocket on :7778
```

You should see:

```
2026/10/24 10:43:12 INFO restored games count=0 data-dir=data
2026/10/24 10:43:12 INFO kaiju-server listening addr=[::]:7777
2026/10/24 10:43:12 INFO websocket listening addr=ws://[::]:7778/ws
```

Flags:

| flag          | default | meaning |
|---------------|---------|---------|
| `-addr`       | `:7777` | TCP address to listen on (`127.0.0.1:7777` = local only) |
| `-ws-addr`    | `:7778` | WebSocket address (path `/ws`); `-ws-addr=` (empty) turns it off |
| `-ws-origins` |         | extra hosts browsers may connect from, comma-separated (the server's own host is always allowed) |
| `-data-dir`   | `data`  | where the crash-recovery log lives; `-data-dir=` (empty) turns persistence off. The log holds session tokens: keep it out of synced folders |
| `-db`         | `data/chess.db` | SQLite database of accounts, ratings and finished games; `-db=` (empty) runs guests-only |
| `-backup`     |         | write a consistent copy of the `-db` database to this new file and exit. Safe while a server is running |
| `-trusted-proxies` |    | CIDRs of reverse proxies (e.g. Caddy) whose PROXY headers and `X-Forwarded-For` give the real player address. Leave empty when players connect directly |
| `-plugins`    |         | plugins to enable, e.g. `gamelog:./pgn,bookonly:book.txt` (see ARCHITECTURE.md) |
| `-ai-depth`   | `6`     | maximum AI search depth; the AI also respects its clock |
| `-gogc`       | `200`   | Go GC target; see `app.DefaultGCPercent` and TESTING.md |

Time controls are written as minutes + increment seconds, for example `5+3`.
Add `d` and seconds for a delay: `5+0d3` gives 5 minutes, no increment and a 3-second delay.

**Ctrl+C** stops the server. Games in progress are **not** lost:
- They are in `data/games.wal`, and the next start restores them.
- Clients reconnect on their own and continue where they were.

The same happens after a crash or power cut.

If `go build` says the output file is "used by another process" and no server is running,
OneDrive or antivirus is scanning the new exe. Wait a moment, or build to a folder outside OneDrive.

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
2. It copies every client source file into `third_party/kaiju/src/`, except tests and `stub.go`.
   They are prefixed `chess_` so nothing of Kaiju's is overwritten.
3. It moves Kaiju's demo `main.test.go` aside, because the demo also defines `getGame()`.
   Then it runs `go build -tags kaiju` inside `third_party/kaiju/src`.
4. It puts everything back, so the submodule is left exactly as it was.

It then assembles `bin/client/`:
- `chess-kaiju.exe`
- `game_content/`, holding Kaiju's stock shaders, materials and fonts, our board scan saved as `board_scan.glb`,
  and the sound effects (`move.wav`, `capture.wav`, ...). The sounds are synthesized by
  `go run ./client/kaiju game_content` (`client/kaiju/sound.go`), so no audio files live in the repo.

The `kaiju` build tag is what makes this work. `client/kaiju/chess_game.go`
only compiles with that tag. Without it, a tiny `stub.go` supplies `main()`,
so `go test ./...` in this repo can still test the client's logic without
Kaiju or a GPU.

### Prerequisites

The quickest route on Windows 10/11 is winget, in an ordinary terminal:

```powershell
winget install --id GoLang.Go --exact
winget install --id BrechtSanders.WinLibs.POSIX.MSVCRT --exact
```

The second is mingw64 (gcc). It is the MSVCRT build, which matches Kaiju's prebuilt libraries.

Then open a **new** terminal, so PATH picks both up, and check each one:

| need                  | check                     | expected                       | get it |
|-----------------------|---------------------------|--------------------------------|--------|
| Go **1.26+**, 64-bit  | `go version`              | `go1.26` or newer              | <https://go.dev/dl/>, the windows-amd64 .msi |
|                       | `go env GOARCH`           | `amd64`                        | |
| C compiler (for cgo)  | `gcc --version`           | prints a version               | mingw64, see below |
| Vulkan                | `vulkaninfo --summary`    | lists your GPU                 | GPU driver / [Vulkan SDK](https://vulkan.lunarg.com/sdk/home) |
| DirectX runtime       | (only if you see `XINPUT1_3.dll` errors) | | [DirectX End-User Runtime](https://www.microsoft.com/en-us/download/details.aspx?id=35) |

**Installing mingw64 by hand instead.** Kaiju's author uses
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

While a client is running, Windows locks its exe, so a rebuild into `bin/client` fails.
Build into another folder instead:

```powershell
powershell -ExecutionPolicy Bypass -File scripts/build-client.ps1 -OutDir C:\temp\chess-client
```

### Run

Start the server first (part 1). Then:

```powershell
cd bin/client
./chess-kaiju.exe
```

Run it from `bin/client`, because Kaiju looks for `game_content/` relative to the current folder.

The main menu offers **Play AI**, **Find opponent** and the time controls
1+0, 3+2, 5+3, 10+0 and 5+0d3 (5 minutes with a 3-second delay). It also has the
AI's level, from **Beginner** (1) to **Master** (5, the full engine). The default
is **Club** (3).

**Log in / Register** opens a name and password form; press Enter or click
**Log in**, or **Register** to create the account (Esc goes back). Without
`KAIJU_CHESS_TLS=1` the password crosses the network unencrypted, so use TLS for
any server that isn't on your own machine (names 3–20 letters, digits or
`_`; passwords 8+ characters). Once you're signed in, the menu shows your name
and rating, a **Rated** toggle for **Find opponent**, and **History**. History lists
your finished games. Click one to replay it, and step through the moves with
**Prev** / **Next** or the arrow keys; **Back** or Esc returns. In a game, the panel
on the left shows both clocks, whose move it is, the last move, messages and the game
buttons; when the game ends a panel shows the result and why, with **New game**.
Every button has a key:

| key / mouse      | action                                    |
|------------------|-------------------------------------------|
| **1**-**5**      | menu: pick a time control                 |
| **A**            | menu: play against the AI (you are white) |
| **P**            | menu: join the queue for a human opponent |
| click, click     | select one of your pieces, then a green target square; a pawn reaching the last rank asks **Q**ueen, **R**ook, **B**ishop or k**N**ight |
| **D**            | offer a draw, or accept the opponent's offer |
| **H**            | hint: the AI's best move is shown in blue; the panel shows its evaluation and the next two candidate moves |
| ←, →, Esc        | replay: previous move, next move, back to the history |
| right-drag       | turn the camera around the board |
| mouse wheel      | zoom in and out |
| **C**            | reset the camera to the starting view |
| **R**, **R**     | resign (press twice within 3 s)           |
| **N**            | after a game: back to the menu            |

Moves slide into place, captured pieces fade out, and there are sounds for a move,
a capture, check, the end of the game and your clock passing 10 seconds.

Environment variables:

| variable           | default          | meaning                    |
|--------------------|------------------|----------------------------|
| `KAIJU_CHESS_ADDR` | `127.0.0.1:7777` | server to connect to       |
| `KAIJU_CHESS_TC`   | `5+3`            | time control selected in the menu; one that is not a preset, e.g. `7+5`, is added to the list |
| `KAIJU_CHESS_TLS`  | unset            | `1` connects over TLS, e.g. to Caddy's port 7443 on a deployed server (`KAIJU_CHESS_ADDR=chess.example.com:7443`); see [deploy/README.md](../deploy/README.md) |
| `KAIJU_CHESS_TLS_INSECURE` | unset    | `1` skips the certificate check. Only for a local Caddy using its internal CA; never against a real server |

To play two humans on one machine:
1. Open two terminals in `bin/client` and run `./chess-kaiju.exe` in each.
2. Press **P** in both windows.

Reconnecting:
- **The client remembers its game** in `bin/client/session.token`. Close the window
  mid-game and start it again, and you are back in the same game, same colour.
- **A network drop is handled while the client runs.** It retries automatically
  (0.5 s, 1 s, 2 s, … up to 8 s) and the server restores the game.
- **A server restart** works the same way, through the crash-recovery log.

Two clients on one machine need separate folders: copy `bin/client` to a second folder.
Otherwise they share one token file and so one seat.

### The board scan

`source/Polycam auto shoot .glb` is a photogrammetry scan of a real wooden set.
The board and all 32 pieces are fused into one mesh, so the pieces cannot move
independently. The client therefore shows the scan as **static scenery behind
the play board**, and plays on a generated 8×8 board with simple pieces.
Its placement is set by the `scan*` constants at the top of `client/kaiju/chess_game.go`.
If it appears in the wrong place or at the wrong size, tune those.

The pieces on the play board are the modelled set in `source/chess_pieces.glb`
(CC BY 4.0, credited in [CREDITS.md](../CREDITS.md)). The build copies it into `game_content/`; the
client tints each body white or black and scales the set to fit a square. If the file is
missing the client falls back to generated pieces (`client/kaiju/pieces.go`): profiles
turned on a lathe, and an extruded silhouette for the knight's head and the king's cross.
Their shapes are the `pieceProfiles` table there.

The scan has no vertex normals, and Kaiju's own glTF loader requires them. So the client
reads it with its own small loader (`client/kaiju/glb.go`), which computes them.

If someone later splits the scan into per-piece meshes in Blender, swap them in
for `PieceMesh` in `pieces.go`.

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
| the panel says `connection lost, reconnecting...` | server not running, or `KAIJU_CHESS_ADDR` is wrong |
| clicks select the wrong square (mirrored top-to-bottom) | the client passes `Mouse.Position()` to `TryPlaneHit` as Kaiju's editor does (see `input()` in `chess_game.go`); if your platform differs, flip Y there: `pos := mouse.Position(); pos.SetY(float32(g.host.Window.Height()) - pos.Y())` and pass `pos` |
| `go: go.mod requires go >= 1.26` while building the server | you are inside `third_party/kaiju`; build the server from the repo root |
| the client rejoins an old game you don't want | delete `bin/client/session.token` |
| no sound, or `sound not loaded` in the client log | no audio output device, or `game_content/*.wav` missing: re-run the build script |
| `board scan not loaded` in the client log | `game_content/board_scan.glb` is missing or not a GLB; re-run the build script |
