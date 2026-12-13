# Builds libmimox_controlplane.so and packages the Android V3 APK. The build
# passes -PmimoxV3ControlPlane=true so a missing control plane library fails
# loudly.
#
# Usage:
#   pwsh tools/build_v3_android.ps1 [-Abis arm64-v8a] [-NdkDir <path>] [-MinSdk 26] [-Version dev] [-SkipApk] [-Release]
#
# -Release builds app-release.apk and individual ARM APKs for exactly the requested ABIs, signed with
# the keystore from android/key.properties or the MIMOX_KEYSTORE_* variables
# (see android/key.properties.example); Gradle refuses without them.
#
# Gradle packages build/v3/android/jniLibs automatically when it exists; plain
# builds without it (CI's compileDebugKotlin / testDebugUnitTest) still pass.
[CmdletBinding()]
param(
    [ValidateSet('arm64-v8a', 'armeabi-v7a', 'x86_64')]
    [string[]]$Abis = @('arm64-v8a','armeabi-v7a','x86_64'),
    [string]$NdkDir = '',
    [ValidateRange(26, 99)]
    [int]$MinSdk = 26,
    [string]$Version = 'dev',
    [switch]$SkipApk,
    [switch]$Release
)
$ErrorActionPreference = 'Stop'
Set-StrictMode -Version Latest

$root = Split-Path $PSScriptRoot -Parent
$controlPlaneBuild = Join-Path $root 'controlplane/build_android.ps1'
$v3JniLibs = Join-Path $root 'build/v3/android/jniLibs'
$mainJniLibs = Join-Path $root 'android/app/src/main/jniLibs'

# 1. Verify legacy native libraries exist for every requested ABI so we never
# silently package an incomplete APK.
$missing = [System.Collections.Generic.List[string]]::new()
foreach ($abi in $Abis) {
    foreach ($lib in 'libmimox_core.so', 'libxray.so') {
        $path = Join-Path (Join-Path $mainJniLibs $abi) $lib
        if (-not (Test-Path -LiteralPath $path -PathType Leaf)) {
            $missing.Add("$abi/$lib ($path)")
        }
    }
}
if ($missing.Count -gt 0) {
    Write-Error ("Missing required Android native libraries under ${mainJniLibs}:`n  - " +
        ($missing -join "`n  - ") +
        "`nBuild libmimox_core.so with: pwsh core/build_android.ps1 -Abis $($Abis -join ',')" +
        "`nand place libxray.so in android/app/src/main/jniLibs/<abi>/libxray.so.")
    exit 1
}

# 2. Build libmimox_controlplane.so into build/v3/android/jniLibs/<abi>.
Write-Host "==> Building libmimox_controlplane.so for: $($Abis -join ', ')"
$buildArgs = @{
    Abis    = $Abis
    MinSdk  = $MinSdk
    OutDir  = $v3JniLibs
    Version = $Version
}
if ($NdkDir) {
    $buildArgs['NdkDir'] = $NdkDir
}
& $controlPlaneBuild @buildArgs

foreach ($abi in $Abis) {
    $cpLib = Join-Path (Join-Path $v3JniLibs $abi) 'libmimox_controlplane.so'
    if (-not (Test-Path -LiteralPath $cpLib -PathType Leaf)) {
        throw "Expected control plane library was not produced: $cpLib"
    }
}

if ($SkipApk) {
    Write-Host "==> -SkipApk specified; control plane libraries ready under $v3JniLibs"
    exit 0
}

# 3. Package the V3 APK; mimoxV3ControlPlane=true makes the libraries mandatory.
$mode = if ($Release) { 'release' } else { 'debug' }
$flutterArgs = @('build', 'apk', "--$mode")
if ($Release) {
    # Only the ABIs whose native libraries were checked above.
    $platforms = $Abis | ForEach-Object {
        switch ($_) { 'arm64-v8a' { 'android-arm64' } 'armeabi-v7a' { 'android-arm' } 'x86_64' { 'android-x64' } }
    }
    $flutterArgs += "--target-platform=$($platforms -join ',')"
}
$split = $Release -and $Abis.Count -gt 1
if ($split) { $flutterArgs += '--split-per-abi' }
$savedGradleProp = [Environment]::GetEnvironmentVariable('ORG_GRADLE_PROJECT_mimoxV3ControlPlane')
Push-Location -LiteralPath $root
try {
    $env:ORG_GRADLE_PROJECT_mimoxV3ControlPlane = 'true'
    Write-Host "==> Packaging V3 $mode APK (-PmimoxV3ControlPlane=true): flutter $($flutterArgs -join ' ')"
    & flutter @flutterArgs
    if ($LASTEXITCODE -ne 0) {
        throw "flutter build apk failed with exit code $LASTEXITCODE"
    }
}
finally {
    [Environment]::SetEnvironmentVariable('ORG_GRADLE_PROJECT_mimoxV3ControlPlane', $savedGradleProp)
    Pop-Location
}

$apk = Join-Path $root "build/app/outputs/flutter-apk/app-$mode.apk"
if ($split) {
    $releaseDir = Join-Path $root 'build/app/outputs/apk/release'
    $metadata = Get-Content -Raw "$releaseDir/output-metadata.json" | ConvertFrom-Json
    if (($metadata.elements.versionCode | Sort-Object -Unique | Measure-Object).Count -ne 1) {
        throw "APK versions differ across ABIs"
    }
    Copy-Item -LiteralPath "$releaseDir/app-universal-release.apk" -Destination $apk
    foreach ($abi in $Abis) {
        $single = "$releaseDir/app-$abi-release.apk"
        $archive = [System.IO.Compression.ZipFile]::OpenRead($single)
        try {
            $names = $archive.Entries.FullName
            if ($names -match "^lib/(?!$abi/)") { throw "Unexpected ABI in $single" }
            foreach ($lib in 'libapp.so','libflutter.so','libmimox_core.so','libmimox_controlplane.so','libxray.so') {
                if ($names -notcontains "lib/$abi/$lib") { throw "$single lacks $lib" }
            }
        } finally { $archive.Dispose() }
    }
}
if (-not (Test-Path -LiteralPath $apk -PathType Leaf)) {
    throw "Expected APK not found: $apk"
}

# 4. Verify the APK actually contains all three native libraries per requested ABI.
Add-Type -AssemblyName System.IO.Compression.FileSystem
$zip = [System.IO.Compression.ZipFile]::OpenRead($apk)
try {
    $entries = [System.Collections.Generic.HashSet[string]]::new([StringComparer]::Ordinal)
    foreach ($entry in $zip.Entries) {
        [void]$entries.Add($entry.FullName)
    }
    foreach ($abi in $Abis) {
        foreach ($lib in 'libmimox_core.so', 'libmimox_controlplane.so', 'libxray.so') {
            $expected = "lib/$abi/$lib"
            if (-not $entries.Contains($expected)) {
                throw "Built APK is missing $expected"
            }
        }
    }
}
finally {
    $zip.Dispose()
}

Write-Host "==> Built V3 $mode APK: $apk ($((Get-Item -LiteralPath $apk).Length) bytes)"
Write-Host "    sha256 $((Get-FileHash -Algorithm SHA256 -LiteralPath $apk).Hash.ToLowerInvariant())"
Write-Host "    Verified libmimox_core.so, libmimox_controlplane.so and libxray.so for: $($Abis -join ', ')"
Write-Host "Install on device: adb install -r `"$apk`""
