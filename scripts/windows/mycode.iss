; Inno Setup 6 installer script for MyCode.
; Invoked by scripts/package-windows.ps1 via iscc.exe with preprocessor defines:
;   AppVersion, NumericVersion, ArchAllowed, ArchInstall64Bit,
;   ExePath, LicensePath, IconPath, OutputDir, OutputBaseFilename

#ifndef AppVersion
  #define AppVersion "dev"
#endif
#ifndef NumericVersion
  #define NumericVersion "0.0.1.0"
#endif
#ifndef ArchAllowed
  #define ArchAllowed "x64compatible"
#endif
#ifndef ArchInstall64Bit
  #define ArchInstall64Bit "x64compatible"
#endif

[Setup]
; Stable GUID identifies MyCode across upgrades (do not change between releases).
AppId={{8F3B5C1E-6A42-4D9B-9E27-3C7F1A8E4B20}
AppName=MyCode
AppVersion={#AppVersion}
AppVerName=MyCode {#AppVersion}
AppPublisher=MyCode
AppPublisherURL=https://github.com/wfu-work/mycode
AppSupportURL=https://github.com/wfu-work/mycode/issues
AppUpdatesURL=https://github.com/wfu-work/mycode/releases
VersionInfoVersion={#NumericVersion}
VersionInfoProductName=MyCode
VersionInfoProductVersion={#NumericVersion}
VersionInfoDescription=MyCode Setup
; Per-user install under %LocalAppData%\Programs\MyCode so in-app self-updates
; can replace MyCode.exe without requiring UAC elevation; /ALLUSERS remains
; available for enterprise silent installs.
DefaultDirName={autopf}\MyCode
DisableProgramGroupPage=yes
PrivilegesRequired=lowest
PrivilegesRequiredOverridesAllowed=commandline
ArchitecturesAllowed={#ArchAllowed}
ArchitecturesInstallIn64BitMode={#ArchInstall64Bit}
OutputDir={#OutputDir}
OutputBaseFilename={#OutputBaseFilename}
SetupIconFile={#IconPath}
UninstallDisplayIcon={app}\MyCode.exe
UninstallDisplayName=MyCode
Compression=lzma2/max
SolidCompression=yes
WizardStyle=modern
CloseApplications=yes
RestartApplications=no

[Languages]
Name: "english"; MessagesFile: "compiler:Default.isl"

[Tasks]
Name: "desktopicon"; Description: "{cm:CreateDesktopIcon}"; GroupDescription: "{cm:AdditionalIcons}"

[Files]
Source: "{#ExePath}"; DestDir: "{app}"; Flags: ignoreversion
Source: "{#UniversalPath}"; DestDir: "{app}\catalog"; DestName: "mycode-agent-universal.mcpkg"; Flags: ignoreversion
Source: "{#LicensePath}"; DestDir: "{app}"; Flags: ignoreversion

[Icons]
Name: "{autoprograms}\MyCode"; Filename: "{app}\MyCode.exe"; Comment: "Parallel AI coding agents in isolated Git worktrees"
Name: "{autodesktop}\MyCode"; Filename: "{app}\MyCode.exe"; Comment: "Parallel AI coding agents in isolated Git worktrees"; Tasks: desktopicon

[Run]
Filename: "{app}\MyCode.exe"; Description: "{cm:LaunchProgram,MyCode}"; Flags: nowait postinstall skipifsilent

[UninstallDelete]
; Clean up the previous-binary backup left behind by MyCode's in-app updater.
Type: files; Name: "{app}\MyCode.exe.old"
