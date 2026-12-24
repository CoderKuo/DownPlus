#Requires -Version 5.1
# Offline, x64, file-only development package. Author and inspect databases
# only: no install session, custom actions, shortcuts, signing or elevation.
# The development product has its own identity and directory. Remove a previous
# build in Windows Settings before installing another build of this channel.
[CmdletBinding()]
param(
    [Parameter(Mandatory)][string] $BinDir,
    [Parameter(Mandatory)][string] $Version,
    [Parameter(Mandatory)][string] $OutDir,
    [switch] $Optimized
)
Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'

function Local-Path([string] $Path) {
    if ($Path -notmatch '^[A-Za-z]:[\\/]' -or $Path.Substring(2).Contains(':')) {
        throw 'Only absolute local drive paths are supported.'
    }
    $full = [IO.Path]::GetFullPath($Path)
    $drive = [IO.DriveInfo]::new([IO.Path]::GetPathRoot($full))
    if ($drive.DriveType -notin 'Fixed','Removable','Ram') { throw 'Expected a local drive.' }
    for ($p = [IO.DirectoryInfo]::new($full); $null -ne $p; $p = $p.Parent) {
        if ($p.Exists -and ($p.Attributes -band [IO.FileAttributes]::ReparsePoint)) {
            throw "Reparse point not allowed: $p"
        }
    }
    return $full
}

function Assert-Amd64([string] $Path) {
    $reader = [IO.BinaryReader]::new([IO.File]::OpenRead($Path))
    try {
        if ($reader.ReadUInt16() -ne 0x5a4d) { throw "Not a PE file: $Path" }
        $reader.BaseStream.Position = 60
        $offset = $reader.ReadUInt32()
        $reader.BaseStream.Position = $offset
        if ($reader.ReadUInt32() -ne 0x4550 -or $reader.ReadUInt16() -ne 0x8664) {
            throw "Not an amd64 PE file: $Path"
        }
        $reader.BaseStream.Position = $offset + 24
        if ($reader.ReadUInt16() -ne 0x20b) { throw "Expected PE32+: $Path" }
    } finally { $reader.Dispose() }
}

# Windows Installer's native IDT table format. Generate each schema and keep
# its rows in memory to compare with a separate, read-only database handle.
function New-Table($Name, $Columns, $Types, $Keys) {
    $tables[$Name] = [Collections.Generic.List[string]]::new()
    $tables[$Name].Add($Columns.Replace(' ', "`t"))
    $tables[$Name].Add($Types.Replace(' ', "`t"))
    $tables[$Name].Add("$Name $Keys".Replace(' ', "`t"))
}
function Add-Row($Table, [object[]] $Cells) {
    if ($tables[$Table][0].Split("`t").Count -ne $Cells.Count) { throw "Invalid row for $Table" }
    $tables[$Table].Add(($Cells -join "`t"))
}

function Set-InstallerTables {
    New-Table Property 'Property Value' 's72 l0' Property
    $props = [ordered]@{
        ProductName = "DownPlus Development $Version (x64)"
        ProductCode = '{49054355-1AB7-493B-B1C2-ED8F82A5E375}'
        ProductVersion = $numeric; ProductLanguage = '1033'; Manufacturer = 'DownPlus'
        ARPNOMODIFY = '1'; ARPNOREPAIR = '1'; LIMITUI = '1'; INSTALLLEVEL = '1'
    }
    foreach ($key in $props.Keys) { Add-Row Property @($key, $props[$key]) }
    # ALLUSERS is deliberately absent. A command-line per-machine override
    # and a fresh install over an existing development directory are rejected.
    New-Table LaunchCondition 'Condition Description' 's255 l255' Condition
    Add-Row LaunchCondition @('NOT ALLUSERS', 'DownPlus Development is a per-user package only.')
    Add-Row LaunchCondition @('Installed OR NOT DPDEVEXISTS', 'The development folder already exists. Move it aside before installing.')
    New-Table AppSearch 'Property Signature_' 's72 s72' 'Property Signature_'
    Add-Row AppSearch @('DPDEVEXISTS', 'ExistingDevFolder')
    New-Table DrLocator 'Signature_ Parent Path Depth' 's72 S72 S255 I2' 'Signature_ Parent Path'
    Add-Row DrLocator @('ExistingDevFolder', '', '[LocalAppDataFolder]Programs\DownPlusDev', 0)
    New-Table Directory 'Directory Directory_Parent DefaultDir' 's72 S72 l255' Directory
    Add-Row Directory @('TARGETDIR', '', 'SourceDir')
    Add-Row Directory @('LocalAppDataFolder', 'TARGETDIR', '.')
    Add-Row Directory @('DevPrograms', 'LocalAppDataFolder', 'Programs')
    Add-Row Directory @('DownPlusDevDir', 'DevPrograms', 'DPLUSDEV|DownPlusDev')
    New-Table Feature 'Feature Feature_Parent Title Description Display Level Directory_ Attributes' 's38 S38 L64 L255 I2 i2 S72 i2' Feature
    Add-Row Feature @('Main', '', 'DownPlus', '', 1, 1, '', 8)
    New-Table Component 'Component ComponentId Directory_ Attributes Condition KeyPath' 's72 S38 s72 i2 S255 S72' Component
    New-Table FeatureComponents 'Feature_ Component_' 's38 s72' 'Feature_ Component_'
    New-Table File 'File Component_ FileName FileSize Version Language Attributes Sequence' 's72 s72 l255 i4 S72 S20 I2 i2' File
    New-Table MsiFileHash 'File_ Options HashPart1 HashPart2 HashPart3 HashPart4' 's72 i2 i4 i4 i4 i4' File_
    New-Table Media 'DiskId LastSequence DiskPrompt Cabinet VolumeLabel Source' 'i2 i2 L64 S255 S32 S72' DiskId
    Add-Row Media @(1, $files.Count, '', '#downplus.cab', '', '')
    $sequence = 0
    foreach ($file in $files) {
        $sequence++
        $id = $file.Id
        $src = Join-Path $work $file.Name
        # 256 = 64-bit component; 128 = never overwrite existing key file.
        Add-Row Component @("C$id", $file.Guid, 'DownPlusDevDir', 384, '', $id)
        Add-Row FeatureComponents @('Main', "C$id")
        Add-Row File @($id, "C$id", $file.MsiName, [IO.FileInfo]::new($src).Length, '', '', 512, $sequence)
        $hash = $installer.FileHash($src, 0)
        try { Add-Row MsiFileHash @($id, 0, $hash.IntegerData(1), $hash.IntegerData(2), $hash.IntegerData(3), $hash.IntegerData(4)) }
        finally { [void][Runtime.InteropServices.Marshal]::FinalReleaseComObject($hash) }
    }
    # Null FileName targets the empty directory only, never unrelated files.
    New-Table RemoveFile 'FileKey Component_ FileName DirProperty InstallMode' 's72 s72 L255 s72 i2' FileKey
    Add-Row RemoveFile @('RemoveEmptyDevDir', 'CDPMain', '', 'DownPlusDevDir', 2)
    $cost = [ordered]@{ AppSearch=50; LaunchConditions=100; CostInitialize=800; FileCost=900; CostFinalize=1000 }
    $execute = [ordered]@{
        InstallValidate=1400; InstallInitialize=1500; ProcessComponents=1600
        UnpublishFeatures=1800; RemoveFiles=3500; RemoveFolders=3600; InstallFiles=4000
        RegisterUser=6000; RegisterProduct=6100; PublishFeatures=6300; PublishProduct=6400; InstallFinalize=6600
    }
    foreach ($table in 'InstallUISequence','InstallExecuteSequence') {
        New-Table $table 'Action Condition Sequence' 's72 S255 I2' Action
        foreach ($action in $cost.Keys) { Add-Row $table @($action, '', $cost[$action]) }
    }
    Add-Row InstallUISequence @('ExecuteAction', '', 1300)
    foreach ($action in $execute.Keys) { Add-Row InstallExecuteSequence @($action, '', $execute[$action]) }
}

function New-Database {
    $db = $installer.OpenDatabase($msi, 3) # create, transacted
    try {
        foreach ($table in $tables.Keys) {
            [IO.File]::WriteAllLines((Join-Path $work "$table.idt"), $tables[$table], [Text.Encoding]::ASCII)
            try { $db.Import($work, "$table.idt") }
            catch { throw "Cannot import $table : $_" }
        }
        $info = $db.SummaryInformation($summary.Count)
        try {
            foreach ($id in $summary.Keys) { $info.Property($id) = $summary[$id] }
            $info.Persist()
        } finally { [void][Runtime.InteropServices.Marshal]::FinalReleaseComObject($info) }
        $view = $db.OpenView('SELECT `Name`, `Data` FROM `_Streams`')
        $record = $installer.CreateRecord(2)
        try {
            $view.Execute()
            $record.StringData(1) = 'downplus.cab'
            $record.SetStream(2, $cab)
            $view.Modify(1, $record)
        } finally {
            $view.Close()
            [void][Runtime.InteropServices.Marshal]::FinalReleaseComObject($record)
            [void][Runtime.InteropServices.Marshal]::FinalReleaseComObject($view)
        }
        $db.Commit()
    } finally { [void][Runtime.InteropServices.Marshal]::FinalReleaseComObject($db) }
}

function Test-Database {
    $db = $installer.OpenDatabase($msi, 0) # read-only, never open an install session
    try {
        $info = $db.SummaryInformation(0)
        try {
            foreach ($id in $summary.Keys) {
                if ($info.Property($id) -cne $summary[$id]) { throw "Incorrect summary property $id" }
            }
        } finally { [void][Runtime.InteropServices.Marshal]::FinalReleaseComObject($info) }
        foreach ($table in $tables.Keys) {
            $view = $db.OpenView("SELECT * FROM ``$table``")
            try {
                $view.Execute()
                $actual = while ($record = $view.Fetch()) {
                    try {
                        $fields = foreach ($index in 1..$record.FieldCount()) { $record.StringData($index) }
                        $fields -join "`t"
                    } finally { [void][Runtime.InteropServices.Marshal]::FinalReleaseComObject($record) }
                }
                $expected = $tables[$table] | Select-Object -Skip 3
                if (Compare-Object -ReferenceObject @($expected) -DifferenceObject @($actual) -CaseSensitive) {
                    throw "Incorrect MSI table: $table"
                }
            } finally {
                $view.Close()
                [void][Runtime.InteropServices.Marshal]::FinalReleaseComObject($view)
            }
        }
        $view = $db.OpenView('SELECT `Data` FROM `_Streams` WHERE `Name` = ''downplus.cab''')
        try {
            $view.Execute()
            $record = $view.Fetch()
            $stream = [IO.File]::Open($embedded, 'CreateNew', 'Write')
            try {
                $left = $record.DataSize(1)
                if ($left -ne [IO.FileInfo]::new($cab).Length) { throw 'Incorrect CAB size.' }
                # msiReadStreamInteger returns one unsigned byte per UTF-16 character.
                $encoding = [Text.Encoding]::GetEncoding(28591)
                while ($left -gt 0) {
                    $chunk = $encoding.GetBytes($record.ReadStream(1, [Math]::Min([int]$left, 262144), 1))
                    if (!$chunk.Length) { throw 'Truncated embedded CAB.' }
                    $stream.Write($chunk, 0, $chunk.Length)
                    $left -= $chunk.Length
                }
            } finally {
                $stream.Dispose()
                [void][Runtime.InteropServices.Marshal]::FinalReleaseComObject($record)
            }
        } finally {
            $view.Close()
            [void][Runtime.InteropServices.Marshal]::FinalReleaseComObject($view)
        }
    } finally { [void][Runtime.InteropServices.Marshal]::FinalReleaseComObject($db) }
}

function Get-Sha256($Path) { (Get-FileHash -LiteralPath $Path -Algorithm SHA256).Hash.ToLowerInvariant() }

if ($Version -cnotmatch '\A(0|[1-9][0-9]{0,2})\.(0|[1-9][0-9]{0,2})\.(0|[1-9][0-9]{0,4})(?:-[A-Za-z0-9]+(?:\.[A-Za-z0-9]+)*)?\z' -or
    $Version.Length -gt 48 -or [int]$Matches[1] -gt 255 -or [int]$Matches[2] -gt 255 -or [int]$Matches[3] -gt 65535) {
    throw 'Expected an MSI-compatible version such as 2.0.0-dev.0.'
}
$numeric = $Version.Split('-')[0]
$BinDir = Local-Path $BinDir
$OutDir = Local-Path $OutDir
$suffix = if ($Optimized) { '-optimized' } else { '' }
$name = "DownPlus-$Version-windows-amd64$suffix.msi"
$output = Join-Path $OutDir $name
if ((Test-Path -LiteralPath $output) -or (Test-Path -LiteralPath "$output.sha256")) { throw 'Output already exists; choose a fresh directory.' }
$files = @(
    @{ Id='DPMain'; Name='DownPlus.exe'; MsiName='DownPlus.exe'; Guid='{0D6031E1-139E-440F-95BC-25EB9DB26565}' }
    @{ Id='DPDaemon'; Name='downplus-daemon.exe'; MsiName='DPDAEMON.EXE|downplus-daemon.exe'; Guid='{8D7B654C-B59F-41E2-AA3C-3F56AD65071F}' }
    @{ Id='DPCli'; Name='downplus-cli.exe'; MsiName='DPCLI.EXE|downplus-cli.exe'; Guid='{924D829E-385E-4E75-AC59-08191F176200}' }
)
$tables = [ordered]@{}
$summary = @{
    1=1252; 2='Installation Database'; 3="DownPlus Development $Version"; 4='DownPlus'
    7='x64;1033'; 9=[guid]::NewGuid().ToString('B').ToUpperInvariant()
    14=500; 15=10; 18='DownPlus Windows MSI Builder'; 19=2
} # WordCount 10 = compressed media (2) + no elevation required (8).

$work = Join-Path (Local-Path ([IO.Path]::GetTempPath())) ('DownPlusMSI-' + [guid]::NewGuid().ToString('N'))
$null = New-Item -ItemType Directory -Path $work
try {
    $msi = Join-Path $work $name
    $cab = Join-Path $work 'downplus.cab'
    $embedded = Join-Path $work 'readback.cab'
    $ddf = @('.Set Cabinet=ON', '.Set Compress=ON', '.Set CabinetName1=downplus.cab', '.Set DiskDirectoryTemplate=.',
             '.Set MaxDiskSize=0', '.Set MaxCabinetSize=0', '.Set CompressionType=LZX', '.Set CompressionMemory=21',
             '.Set InfFileName=downplus.inf', '.Set RptFileName=downplus.rpt')
    foreach ($file in $files) {
        $source = Join-Path $BinDir $file.Name
        if ($Optimized -and $file.Id -eq 'DPMain') {
            $source = Join-Path $BinDir 'DownPlus-Optimized.exe'
        }
        $item = Get-Item -LiteralPath $source
        if ($item.PSIsContainer -or ($item.Attributes -band [IO.FileAttributes]::ReparsePoint)) { throw "Expected a regular executable: $source" }
        $copy = Join-Path $work $file.Name
        [IO.File]::Copy($source, $copy, $false)
        Assert-Amd64 $copy
        $file.Digest = Get-Sha256 $source
        $ddf += "$($file.Name) $($file.Id)"
    }
    [IO.File]::WriteAllLines((Join-Path $work 'files.ddf'), [string[]]$ddf, [Text.Encoding]::ASCII)
    Push-Location -LiteralPath $work
    try {
        & "$env:SystemRoot\System32\makecab.exe" /F files.ddf | Out-Null
        if ($LASTEXITCODE -ne 0 -or ![IO.File]::Exists($cab)) { throw 'makecab failed.' }
    } finally { Pop-Location }
    $installer = New-Object -ComObject WindowsInstaller.Installer
    try {
        Set-InstallerTables
        New-Database
        Test-Database
    } finally { [void][Runtime.InteropServices.Marshal]::FinalReleaseComObject($installer) }
    if ((Get-Sha256 $embedded) -ne (Get-Sha256 $cab)) { throw 'Embedded CAB differs from generated CAB.' }
    $expanded = Join-Path $work 'expanded'
    [void][IO.Directory]::CreateDirectory($expanded)
    & "$env:SystemRoot\System32\expand.exe" $embedded '-F:*' $expanded | Out-Null
    if ($LASTEXITCODE -ne 0 -or [IO.Directory]::GetFiles($expanded).Length -ne $files.Count) { throw 'Unexpected cabinet contents.' }
    foreach ($file in $files) {
        if ((Get-Sha256 (Join-Path $expanded $file.Id)) -ne $file.Digest) { throw "Hash mismatch: $($file.Name)" }
    }
    $digest = Get-Sha256 $msi
    [IO.File]::WriteAllText("$msi.sha256", "$digest  $name`r`n", [Text.Encoding]::ASCII)
    [void][IO.Directory]::CreateDirectory($OutDir)
    [IO.File]::Copy($msi, $output, $false)
    [IO.File]::Copy("$msi.sha256", "$output.sha256", $false)
    if ((Get-Sha256 $output) -ne $digest) { throw 'Published MSI copy failed SHA-256 verification.' }
    [pscustomobject]@{ Package=$output; SHA256=$digest; VerifiedTables=$tables.Count; VerifiedFiles=$files.Count }
} finally {
    Remove-Item -LiteralPath $work -Recurse -Force
}
