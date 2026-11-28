# Builds bin/ChessInKaiju.zip: everything a friend needs to play, no install.
# They unzip it and double-click chess-kaiju.exe; the game server runs inside
# the client (see startLocalServer in client/kaiju/chess_game.go).
#
# Usage:  powershell -ExecutionPolicy Bypass -File scripts/package.ps1

$ErrorActionPreference = "Stop"
$root  = Split-Path -Parent $PSScriptRoot
$stage = Join-Path $root "bin/ChessInKaiju"
$zip   = Join-Path $root "bin/ChessInKaiju.zip"

# A fresh folder, so no session.token or data/ from your own games ships.
if (Test-Path $stage) { Remove-Item -Recurse -Force $stage }

& (Join-Path $PSScriptRoot "build-client.ps1") -OutDir $stage -Gui

# mingw runtime DLLs the client links against (players don't have mingw).
# Follow them transitively: libstdc++ itself needs libgcc_s and libwinpthread.
$mingw   = Split-Path (Get-Command gcc).Source
$objdump = Join-Path $mingw "objdump.exe"
$todo = @(Join-Path $stage "chess-kaiju.exe")
while ($todo) {
    $next = @()
    foreach ($bin in $todo) {
        foreach ($line in (& $objdump -p $bin | Select-String "DLL Name: (.+)$")) {
            $dll = $line.Matches[0].Groups[1].Value.Trim()
            $src = Join-Path $mingw $dll
            $dst = Join-Path $stage $dll
            if ((Test-Path $src) -and -not (Test-Path $dst)) {
                Copy-Item $src $dst
                $next += $dst
            }
        }
    }
    $todo = $next
}

Copy-Item (Join-Path $root "CREDITS.md") $stage  # the piece model is CC BY 4.0: credit must ship with it

if (Test-Path $zip) { Remove-Item -Force $zip }
Compress-Archive -Path $stage -DestinationPath $zip
Write-Host "Built $zip. Unzip anywhere and double-click chess-kaiju.exe."
