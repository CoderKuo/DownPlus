; Compiled by windows.ps1. No elevated install, app launch, autorun, registry
; associations or wildcard uninstall cleanup. Inno tracks just the files below.
#ifdef DownPlusDev
  #define Product "DownPlus Dev"
  #define ProductID "com.downplus.desktop.dev.inno"
  #define ProgramFolder "DownPlusDevInno"
#else
  #define Product "DownPlus"
  #define ProductID "com.downplus.desktop"
  #define ProgramFolder "DownPlus"
#endif
[Setup]
AppId={#ProductID}
AppName={#Product}
AppVersion={#DownPlusVersion}
AppComments=Requires Microsoft Edge WebView2 Runtime.
DefaultDirName={localappdata}\Programs\{#ProgramFolder}
PrivilegesRequired=lowest
ArchitecturesAllowed={#TargetCPU}
ArchitecturesInstallIn64BitMode={#TargetCPU}
WizardStyle=modern
SetupIconFile=..\..\cmd\desktop\icons\DownPlus.ico
DisableProgramGroupPage=yes
CloseApplications=yes
RestartApplications=no
Compression=lzma2/max
SolidCompression=yes
Uninstallable=yes
UninstallDisplayIcon={app}\DownPlus.exe
OutputDir={#PackageDir}
OutputBaseFilename=DownPlus-{#DownPlusVersion}-windows-{#GoArch}

[Files]
Source: "{#BinaryDir}\DownPlus.exe"; DestDir: "{app}"; Flags: ignoreversion
Source: "{#BinaryDir}\downplus-daemon.exe"; DestDir: "{app}"; Flags: ignoreversion
Source: "{#BinaryDir}\downplus-cli.exe"; DestDir: "{app}"; Flags: ignoreversion

[Icons]
Name: "{userprograms}\{#Product}\{#Product}"; Filename: "{app}\DownPlus.exe"
Name: "{userprograms}\{#Product}\Uninstall {#Product}"; Filename: "{uninstallexe}"
