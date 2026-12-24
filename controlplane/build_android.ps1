# Builds libmimox_controlplane.so, the control plane library for the
# Android app's :core process, for each requested ABI.
#
# Usage: pwsh controlplane/build_android.ps1 [-Abis arm64-v8a,x86_64] [-NdkDir <path>] [-OutDir <path>]
#
# The default output is build/daemon/android/jniLibs/<abi>, outside the APK
# sources: packaging the library into the app is a separate, explicit step.
[CmdletBinding()]
param(
    [ValidateSet('arm64-v8a', 'armeabi-v7a', 'x86_64')]
    [string[]]$Abis = @('arm64-v8a', 'armeabi-v7a', 'x86_64'),
    [string]$NdkDir = '',
    [ValidateRange(26, 99)]
    [int]$MinSdk = 26,
    [string]$OutDir = '',
    [string]$Version = 'dev'
)
$ErrorActionPreference = 'Stop'
Set-StrictMode -Version Latest

if ($Version -notmatch '^[0-9A-Za-z._+-]{1,64}$') { throw "Invalid -Version '$Version'" }

if (-not $NdkDir) {
    $sdk = $env:ANDROID_HOME
    if (-not $sdk) { $sdk = $env:ANDROID_SDK_ROOT }
    if (-not $sdk) { throw 'Set ANDROID_HOME or pass -NdkDir' }
    $ndkRoot = Join-Path $sdk 'ndk'
    if (-not (Test-Path -LiteralPath $ndkRoot -PathType Container)) { throw "No NDK under $ndkRoot; pass -NdkDir" }
    $NdkDir = Get-ChildItem -LiteralPath $ndkRoot -Directory | Sort-Object Name -Descending |
        Select-Object -First 1 -ExpandProperty FullName
    if (-not $NdkDir) { throw "No NDK under $ndkRoot; pass -NdkDir" }
}
# $IsMacOS exists only in PowerShell 7, which is the only edition off Windows.
$hostTag = if ($env:OS -eq 'Windows_NT') { 'windows-x86_64' } elseif ($IsMacOS) { 'darwin-x86_64' } else { 'linux-x86_64' }
$suffix = if ($hostTag -eq 'windows-x86_64') { '.cmd' } else { '' }
$bin = Join-Path $NdkDir "toolchains/llvm/prebuilt/$hostTag/bin"
if (-not (Test-Path -LiteralPath $bin -PathType Container)) { throw "NDK toolchain not found: $bin" }

$targets = @{
    'arm64-v8a'   = @{ GOARCH = 'arm64'; GOARM = ''; CC = "aarch64-linux-android$MinSdk-clang$suffix" }
    'armeabi-v7a' = @{ GOARCH = 'arm'; GOARM = '7'; CC = "armv7a-linux-androideabi$MinSdk-clang$suffix" }
    'x86_64'      = @{ GOARCH = 'amd64'; GOARM = ''; CC = "x86_64-linux-android$MinSdk-clang$suffix" }
}

$moduleDir = $PSScriptRoot
$defaultOut = [IO.Path]::GetFullPath((Join-Path $moduleDir '../build/daemon/android/jniLibs'))
$outRoot = if ($OutDir) { [IO.Path]::GetFullPath($OutDir) } else { $defaultOut }
$ld = "-s -w -buildid= -X main.version=$Version"

$saved = @{}
foreach ($name in 'CGO_ENABLED', 'GOOS', 'GOARCH', 'GOARM', 'CC') {
    $saved[$name] = [Environment]::GetEnvironmentVariable($name)
}
Push-Location -LiteralPath $moduleDir
try {
    foreach ($abi in $Abis) {
        $t = $targets[$abi]
        $cc = Join-Path $bin $t.CC
        if (-not (Test-Path -LiteralPath $cc -PathType Leaf)) { throw "[$abi] compiler not found: $cc" }
        $abiDir = Join-Path $outRoot $abi
        New-Item -ItemType Directory -Force -Path $abiDir | Out-Null
        $final = Join-Path $abiDir 'libmimox_controlplane.so'
        $partial = "$final.partial"

        $env:CGO_ENABLED = '1'
        $env:GOOS = 'android'
        $env:GOARCH = $t.GOARCH
        $env:GOARM = $t.GOARM
        $env:CC = $cc
        Write-Host "==> $abi"
        & go build -tags sqlite_omit_load_extension -trimpath -buildmode=c-shared -ldflags $ld -o $partial ./cmd/mimox-android
        $code = $LASTEXITCODE
        Remove-Item -LiteralPath "$final.partial.h", (Join-Path $abiDir 'libmimox_controlplane.so.h') -ErrorAction SilentlyContinue
        if ($code -ne 0) {
            Remove-Item -LiteralPath $partial -ErrorAction SilentlyContinue
            throw "[$abi] go build failed with exit code $code"
        }
        Move-Item -LiteralPath $partial -Destination $final -Force
        Write-Host "    $final ($((Get-Item -LiteralPath $final).Length) bytes)"
    }
}
finally {
    foreach ($name in $saved.Keys) {
        [Environment]::SetEnvironmentVariable($name, $saved[$name])
    }
    Pop-Location
}
