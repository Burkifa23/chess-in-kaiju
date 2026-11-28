# Builds the Chess in Kaiju desktop client.
#
# Kaiju is a framework you build *inside*, not a library you import: a game is
# Go code placed in Kaiju's own src/ module. This script copies our client
# files into the pinned Kaiju checkout (third_party/kaiju), builds there, and
# puts the result in bin/client/. See docs/BUILD.md for the full walkthrough.
#
# Usage:  powershell -ExecutionPolicy Bypass -File scripts/build-client.ps1 [-OutDir <folder>]
#         -OutDir builds somewhere else, e.g. while a running client locks bin/client.
#         -Gui hides the console window (for the shared zip; logs are then lost).

param([string]$OutDir = "", [switch]$Gui)

$ErrorActionPreference = "Stop"
$root   = Split-Path -Parent $PSScriptRoot
$kaiju  = Join-Path $root "third_party/kaiju"
$src    = Join-Path $kaiju "src"
$out    = if ($OutDir) { [IO.Path]::GetFullPath($OutDir) } else { Join-Path $root "bin/client" }

# 1. Prerequisites. Fail early with a clear message instead of a cgo error later.
if (-not (Test-Path (Join-Path $src "go.mod"))) {
    throw "Kaiju checkout missing. Run: git submodule update --init --recursive"
}
$goVer = (go env GOVERSION) -replace '^go', ''
if ([version]($goVer -replace '[^0-9.].*$', '') -lt [version]"1.26") {
    throw "Kaiju needs Go 1.26 or newer; found go$goVer. Install from https://go.dev/dl/"
}
if ((go env GOARCH) -ne "amd64" -and $IsWindows -ne $false) {
    Write-Warning "GOARCH is $(go env GOARCH); Kaiju on Windows expects amd64."
}
if (-not (Get-Command gcc -ErrorAction SilentlyContinue)) {
    throw "gcc not found. Install mingw64 and add its bin folder (e.g. C:\mingw64\bin) to PATH."
}

# Inside a OneDrive folder Go fails with a bare "cannot find package" for
# Kaiju's own packages, so build from a mirror in TEMP. robocopy /MIR copies
# only what changed, and also wipes leftovers from an interrupted build.
$mirror = Join-Path $env:TEMP "chess-kaiju-src"
robocopy $src $mirror /MIR /NFL /NDL /NJH /NJS /NP | Out-Null
if ($LASTEXITCODE -ge 8) { throw "copying Kaiju to $mirror failed" }
$src = $mirror

# Kaiju links -lXInput, which is XINPUT1_3.dll: a DirectX 2010 redistributable
# DLL most PCs don't have, so the exe fails to start there. XInput9_1_0.dll
# ships with every Windows since Vista and has XInputGetState, the only XInput
# call Kaiju makes. Patched in the mirror only; /MIR restores it next build.
$win = Join-Path $src "platform/windowing/window_windows.go"
$code = [IO.File]::ReadAllText($win)
if ($code -notmatch '-lXInput\b') { throw "Kaiju's XInput link flag moved; re-check $win" }
[IO.File]::WriteAllText($win, ($code -replace '-lXInput\b', '-lxinput9_1_0'))

# The client runs the game server in-process (chessinkaiju/server), so Kaiju's
# module requires ours, read from a mirror for the same OneDrive reason. The
# edits land only in the mirror's go.mod; the next /MIR puts Kaiju's back.
$ours = Join-Path $env:TEMP "chess-src"
robocopy $root $ours /MIR /XD third_party bin .claude .git data /NFL /NDL /NJH /NJS /NP | Out-Null
if ($LASTEXITCODE -ge 8) { throw "copying the repo to $ours failed" }
Push-Location $src
try {
    go mod edit -require "chessinkaiju@v0.0.0" -replace "chessinkaiju=$ours"
    if ($LASTEXITCODE -ne 0) { throw "go mod edit failed" }
} finally { Pop-Location }

# 2. Overlay our client into Kaiju's src. main.test.go is Kaiju's demo game;
#    it defines getGame() too, so it is moved aside while we build.
$demo = Join-Path $src "main.test.go"
$demoBackup = "$demo.disabled"
if (Test-Path $demo) { Move-Item -Force $demo $demoBackup }
$copied = @()
try {
    # Every client source file except tests and the stand-alone stub.
    foreach ($f in Get-ChildItem (Join-Path $root "client/kaiju/*.go")) {
        if ($f.Name -like "*_test.go" -or $f.Name -eq "stub.go") { continue }
        $dst = Join-Path $src ("chess_" + $f.Name)
        Copy-Item -Force $f.FullName $dst
        $copied += $dst
    }

    # 3. Build. CGO is required (Vulkan, audio, physics). The `kaiju` tag
    #    selects chess_game.go and drops our stand-alone stub.
    New-Item -ItemType Directory -Force $out | Out-Null
    $env:CGO_ENABLED = "1"
    Push-Location $src
    try {
        $flags = @("-tags", "kaiju", "-mod=mod")  # -mod=mod: add our module's deps to the mirror's go.sum
        if ($Gui) { $flags += "-ldflags=-H=windowsgui" }
        go build @flags -o (Join-Path $out "chess-kaiju.exe") .
        if ($LASTEXITCODE -ne 0) { throw "go build failed" }
    } finally { Pop-Location }
} finally {
    # Leave the submodule exactly as we found it.
    Remove-Item -Force $copied -ErrorAction SilentlyContinue
    if (Test-Path $demoBackup) { Move-Item -Force $demoBackup $demo }
}

# 4. Content. Kaiju's stock assets (shaders, materials, square.png) plus our
#    board scan, flattened into game_content/ next to the exe. Re-copied on
#    every build so it never goes stale after a Kaiju update.
$content = Join-Path $out "game_content"
New-Item -ItemType Directory -Force $content | Out-Null
& {
    $stock = Join-Path $src "editor/editor_embedded_content/editor_content"
    # Same selection as Kaiju's main.test.go: skip the editor-only folder and shader sources.
    $stockFull = (Resolve-Path $stock).Path
    Get-ChildItem -Recurse -File $stockFull |
        Where-Object {
            $rel = $_.FullName.Substring($stockFull.Length).TrimStart('\', '/')
            $rel -notmatch '^editor[\\/]' -and $rel -notmatch 'renderer[\\/]src'
        } |
        ForEach-Object { Copy-Item -Force $_.FullName (Join-Path $content $_.Name) }
}
Copy-Item -Force (Join-Path $root "source/Polycam auto shoot .glb") (Join-Path $content "board_scan.glb")
Copy-Item -Force (Join-Path $root "source/chess_pieces.glb") (Join-Path $content "chess_pieces.glb")  # CC BY 4.0, see CREDITS.md
# Sound effects are synthesized (client/kaiju/sound.go), not checked in.
Push-Location $root
try {
    go run ./client/kaiju $content
    if ($LASTEXITCODE -ne 0) { throw "sound generation failed" }
} finally { Pop-Location }

Write-Host "Built $out\chess-kaiju.exe"
Write-Host "Run it from that folder (it reads game_content/ relative to the working directory):"
Write-Host "  cd $out; .\chess-kaiju.exe"
