# Builds mimoxd and mimoxctl for the V3 desktop workbench and checks that
# the stock engines sit next to them. The Flutter app finds mimoxd (and its
# engines) next to mimox.exe or in build\v3 when run from the repository:
#
#   powershell -File tools\build_v3_desktop.ps1 [-Mihomo <mihomo.exe>] [-Xray <xray.exe>]
#   flutter run -d windows
#
# Release staging, for tools\build_installer.ps1:
#
#   flutter build windows --release
#   powershell -File tools\build_v3_desktop.ps1 -OutDir build\windows\x64\runner\Release -BuildSvc `
#     -Mihomo <mihomo.exe> -Xray <xray.exe> -VerifyChecksums
#
# V3 is the default entry. Emergency fallback to the old app:
#   flutter run -d windows --dart-define=MIMOX_V3_DAEMON=false
#
# -Mihomo / -Xray copy unmodified upstream binaries, built as
#   controlplane\upstream-manifest.json records (the same pins CI builds).
# -OutDir       target folder (default build\v3).
# -BuildSvc     also builds mimox-svc.exe (pipe protocol v6) from core\.
# -Manifest     another upstream manifest (default controlplane\upstream-manifest.json).
# -VerifyChecksums  also refuses engines whose SHA-256 the manifest does not
#               pin. A pinned hash that does not match always fails.
param(
  [string]$Mihomo,
  [string]$Xray,
  [string]$OutDir,
  [switch]$BuildSvc,
  [string]$Manifest,
  [switch]$VerifyChecksums
)
$ErrorActionPreference = 'Stop'
$root = Split-Path $PSScriptRoot -Parent
$out = Join-Path $root 'build\v3'
if ($OutDir) { $out = if ([IO.Path]::IsPathRooted($OutDir)) { $OutDir } else { Join-Path $root $OutDir } }
if (-not $Manifest) { $Manifest = Join-Path $root 'controlplane\upstream-manifest.json' }
New-Item -ItemType Directory -Force -Path $out | Out-Null

$savedCgo = $env:CGO_ENABLED
$env:CGO_ENABLED = '0'
try {
  Push-Location (Join-Path $root 'controlplane')
  try {
    foreach ($cmd in 'mimoxd', 'mimoxctl') {
      go build -mod=readonly -trimpath -o (Join-Path $out "$cmd.exe") "./cmd/$cmd"
      if ($LASTEXITCODE) { throw "go build ./cmd/$cmd failed (windows, exit $LASTEXITCODE)" }
    }
  } finally { Pop-Location }

  if ($BuildSvc) {
    # Same tags and ldflags as core\build_desktop.ps1, so the service
    # reports the app version it was built with.
    Push-Location (Join-Path $root 'core')
    try {
      $tags = 'with_gvisor,no_tailscale,no_easytier,no_zerotier,no_fake_tcp'
      $mihomoMod = (go list -m -f '{{.Version}}' github.com/metacubex/mihomo)
      $appVer = ((Select-String -Path (Join-Path $root 'pubspec.yaml') -Pattern '^version:\s*([0-9]+\.[0-9]+\.[0-9]+)').Matches[0].Groups[1].Value)
      $ld = "-s -w -buildid= -X github.com/metacubex/mihomo/constant.Version=$mihomoMod -X github.com/seweratian/mimox/core/svc.BuildVersion=$appVer"
      go build -tags $tags -trimpath -ldflags $ld -o (Join-Path $out 'mimox-svc.exe') ./cmd/mimox-svc
      if ($LASTEXITCODE) { throw "go build ./cmd/mimox-svc failed (exit $LASTEXITCODE)" }
    } finally { Pop-Location }
  }
} finally {
  $env:CGO_ENABLED = $savedCgo
}

foreach ($engine in @(@{ Name = 'mihomo.exe'; From = $Mihomo }, @{ Name = 'xray.exe'; From = $Xray })) {
  if ($engine.From) {
    Copy-Item -LiteralPath $engine.From -Destination (Join-Path $out $engine.Name) -Force
  }
}

$missing = @('mihomo.exe', 'xray.exe') | Where-Object { -not (Test-Path -LiteralPath (Join-Path $out $_)) }
if ($missing) {
  Write-Warning ("missing in ${out}: " + ($missing -join ', ') +
    '. Pass -Mihomo / -Xray with upstream binaries built as controlplane\upstream-manifest.json records, or set MIMOX_MIHOMO_BIN / MIMOX_XRAY_BIN.')
  exit 1
}

# Each engine's SHA-256 against the manifest's windows/amd64 pin.
$pins = (Get-Content -LiteralPath $Manifest -Raw | ConvertFrom-Json).engines
$bad = @()
foreach ($name in 'mihomo', 'xray') {
  $e = $pins.$name
  $artifact = $e.artifacts.'windows/amd64'
  $path = Join-Path $out $artifact.file
  $hash = (Get-FileHash -Algorithm SHA256 -LiteralPath $path).Hash.ToLowerInvariant()
  $pin = "$($artifact.sha256)".ToLowerInvariant()
  $state = if (-not $pin) { 'not pinned' } elseif ($pin -eq $hash) { 'matches manifest' } else { "MISMATCH (manifest $pin)" }
  Write-Host ("{0} {1} {2} sha256 {3}  {4}" -f $artifact.file, $e.tag, $e.commit.Substring(0, 12), $hash, $state)
  if (($pin -and $pin -ne $hash) -or ($VerifyChecksums -and -not $pin)) { $bad += $artifact.file }
}
Get-ChildItem -LiteralPath $out -Filter *.exe | Select-Object Name, Length | Format-Table -AutoSize
if ($bad) {
  Write-Warning ("engine checksum check failed for: " + ($bad -join ', ') + " (manifest: $Manifest)")
  exit 1
}
Write-Host 'Run: flutter run -d windows   (old app: --dart-define=MIMOX_V3_DAEMON=false)'
