# Builds dist\MimoX-<version>-setup.exe from the Windows release folder
# (run `flutter build windows --release` first). The setup carries the
# folder zipped inside it, plus uninstall.exe (the same program without the
# payload). Wizard with a choosable folder: core/cmd/mimox-setup.
#
# Needs the Windows SDK's rc.exe (installed with Visual Studio's C++ tools,
# which the Flutter Windows build uses anyway).
$ErrorActionPreference = 'Stop'
$root = Split-Path $PSScriptRoot -Parent
$ver = ((Select-String -Path "$root\pubspec.yaml" -Pattern '^version:\s*([0-9]+)\.([0-9]+)\.([0-9]+)(-[0-9A-Za-z.-]+)?').Matches[0])
$v = $ver.Groups[1..3] | ForEach-Object { $_.Value }
$version = ($v -join '.') + $ver.Groups[4].Value
$rel = "$root\build\windows\x64\runner\Release"
if (-not (Test-Path "$rel\mimox.exe")) { throw "build the Windows release first: $rel\mimox.exe is missing" }
# The V3 app does not run without its daemon, engines and service: refuse
# to package an incomplete folder.
$required = 'mimox.exe', 'mimoxd.exe', 'mimoxctl.exe', 'mihomo.exe', 'xray.exe', 'mimox-svc.exe'
$missing = $required | Where-Object { -not (Test-Path -LiteralPath (Join-Path $rel $_)) }
if ($missing) {
  throw ("$rel is missing: " + ($missing -join ', ') + "`n" +
    "Stage them with:`n" +
    "  flutter build windows --release`n" +
    "  powershell -File tools\build_v3_desktop.ps1 -OutDir build\windows\x64\runner\Release -BuildSvc -Mihomo <mihomo.exe> -Xray <xray.exe> -VerifyChecksums`n" +
    "(engines: unmodified upstream builds as controlplane\upstream-manifest.json records)")
}
Write-Host 'Core binaries packaged:'
foreach ($f in $required) {
  Write-Host ("  {0,-14} sha256 {1}" -f $f, (Get-FileHash -Algorithm SHA256 -LiteralPath (Join-Path $rel $f)).Hash.ToLowerInvariant())
}
$setupDir = "$root\core\cmd\mimox-setup"

# 0. Icon, manifest and version info as a resource object Go links in.
$rc = Get-ChildItem "${env:ProgramFiles(x86)}\Windows Kits\10\bin" -Recurse -Filter rc.exe -ErrorAction SilentlyContinue |
  Where-Object { $_.FullName -match '\\x64\\' } | Sort-Object FullName | Select-Object -Last 1 -ExpandProperty FullName
if (-not $rc) { throw 'rc.exe (Windows SDK) not found' }
Set-Content -Path "$setupDir\version.h" -Encoding ascii -Value @(
  "#define VER_MAJOR $($v[0])", "#define VER_MINOR $($v[1])", "#define VER_PATCH $($v[2])", "#define VER_STRING `"$version`"")
Push-Location $setupDir
try {
  & $rc /nologo /fo setup.res setup.rc
  if ($LASTEXITCODE) { throw 'rc.exe failed' }
} finally { Pop-Location }

$ld = "-s -w -H windowsgui -X main.version=$version"
Push-Location "$root\core"
try {
  go run ./cmd/res2syso -in "$setupDir\setup.res" -out "$setupDir\rsrc_windows_amd64.syso"
  if ($LASTEXITCODE) { throw 'res2syso failed' }
  # 1. The uninstaller goes into the release folder.
  go build -trimpath -ldflags $ld -o "$rel\uninstall.exe" ./cmd/mimox-setup
  if ($LASTEXITCODE) { throw 'uninstaller build failed' }
  # 2. The release folder, zipped, becomes the payload.
  $zip = "$setupDir\payload.zip"
  Remove-Item $zip -ErrorAction SilentlyContinue
  Compress-Archive -Path "$rel\*" -DestinationPath $zip -CompressionLevel Optimal
  # 3. The installer.
  New-Item -ItemType Directory -Force "$root\dist" | Out-Null
  $out = "$root\dist\MimoX-$version-setup.exe"
  go build -trimpath -tags payload -ldflags $ld -o $out ./cmd/mimox-setup
  if ($LASTEXITCODE) { throw 'installer build failed' }
  Remove-Item $zip, "$setupDir\setup.res"
  Get-Item $out | Select-Object Name, Length
} finally {
  Pop-Location
}
