# Builds mimoxd and mimoxctl into build\v3 for the V3 desktop workbench and
# checks that the stock engines sit next to them. The Flutter app finds
# mimoxd (and its engines) there when run from the repository root:
#
#   powershell -File tools\build_v3_desktop.ps1 [-Mihomo <mihomo.exe>] [-Xray <xray.exe>]
#   flutter run -d windows
#
# V3 is the default entry. Emergency fallback to the old app:
#   flutter run -d windows --dart-define=MIMOX_V3_DAEMON=false
#
# -Mihomo / -Xray copy unmodified upstream release binaries into build\v3.
param(
  [string]$Mihomo,
  [string]$Xray
)
$ErrorActionPreference = 'Stop'
$root = Split-Path $PSScriptRoot -Parent
$out = Join-Path $root 'build\v3'
New-Item -ItemType Directory -Force -Path $out | Out-Null

$savedCgo = $env:CGO_ENABLED
$env:CGO_ENABLED = '0'
Push-Location (Join-Path $root 'controlplane')
try {
  foreach ($cmd in 'mimoxd', 'mimoxctl') {
    go build -mod=readonly -trimpath -o (Join-Path $out "$cmd.exe") "./cmd/$cmd"
    if ($LASTEXITCODE) { throw "go build ./cmd/$cmd failed (windows, exit $LASTEXITCODE)" }
  }
} finally {
  Pop-Location
  $env:CGO_ENABLED = $savedCgo
}

foreach ($engine in @(@{ Name = 'mihomo.exe'; From = $Mihomo }, @{ Name = 'xray.exe'; From = $Xray })) {
  if ($engine.From) {
    Copy-Item -LiteralPath $engine.From -Destination (Join-Path $out $engine.Name) -Force
  }
}

$missing = @('mihomo.exe', 'xray.exe') | Where-Object { -not (Test-Path -LiteralPath (Join-Path $out $_)) }
Get-ChildItem -LiteralPath $out -Filter *.exe | Select-Object Name, Length | Format-Table -AutoSize
if ($missing) {
  Write-Warning ("missing in ${out}: " + ($missing -join ', ') +
    '. Pass -Mihomo / -Xray with upstream release binaries, or set MIMOX_MIHOMO_BIN / MIMOX_XRAY_BIN.')
  exit 1
}
Write-Host 'Run: flutter run -d windows   (old app: --dart-define=MIMOX_V3_DAEMON=false)'
