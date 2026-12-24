# Compile only. Installation and removal both use the interactive Inno wizard.
$ErrorActionPreference = 'Stop'
$version = $env:DOWNPLUS_VERSION
$arch = $env:DOWNPLUS_ARCH
if ($version -cnotmatch '^\d+\.\d+\.\d+(-[a-zA-Z0-9.]+)?$') { throw 'Invalid DOWNPLUS_VERSION' }
switch ($arch) {
    'amd64' { $target = 'x64compatible' }
    'arm64' { $target = 'arm64' }
    default { throw 'Only amd64 and arm64 builds are supported.' }
}
$compiler = @(
    "${env:ProgramFiles}\Inno Setup 7\ISCC.exe"
    "${env:ProgramFiles(x86)}\Inno Setup 7\ISCC.exe"
    "${env:ProgramFiles(x86)}\Inno Setup 6\ISCC.exe"
    "$env:LOCALAPPDATA\Programs\Inno Setup 7\ISCC.exe"
    "$env:LOCALAPPDATA\Programs\Inno Setup 6\ISCC.exe"
) | Where-Object { Test-Path -LiteralPath $_ -PathType Leaf } | Select-Object -First 1
if (-not $compiler) {
    $compiler = (Get-Command ISCC.exe -CommandType Application -ErrorAction Stop).Source
}
$base = Join-Path $PSScriptRoot "..\bin\v$version"
$bin = Join-Path $base "windows-$arch\native"
$dest = Join-Path $base 'packages\native'
[void][System.IO.Directory]::CreateDirectory($dest)
$defines = @("/DDownPlusVersion=$version", "/DGoArch=$arch", "/DTargetCPU=$target", "/DBinaryDir=$bin", "/DPackageDir=$dest")
if ($version.Contains('-dev.')) { $defines += '/DDownPlusDev=1' }
& $compiler @defines (Join-Path $PSScriptRoot 'windows.iss')
if ($LASTEXITCODE -ne 0) { throw "ISCC failed: $LASTEXITCODE" }
$name = "DownPlus-$version-windows-$arch.exe"
$package = Join-Path $dest $name
# Windows PowerShell launched from a pwsh runner may not have Get-FileHash.
$hash = [System.Security.Cryptography.SHA256]::Create()
try {
    $stream = [System.IO.File]::OpenRead($package)
    try {
        $sha256 = [System.BitConverter]::ToString($hash.ComputeHash($stream)).Replace('-', '').ToLowerInvariant()
    } finally {
        $stream.Dispose()
    }
} finally {
    $hash.Dispose()
}
[System.IO.File]::WriteAllText("$package.sha256", "$sha256  $name`n", [System.Text.Encoding]::ASCII)
