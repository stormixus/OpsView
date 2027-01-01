[Setup]
AppName=OpsView
AppVersion={#MyAppVersion}
DefaultDirName={localappdata}\Programs\OpsView
DefaultGroupName=OpsView
OutputDir=build\bin
OutputBaseFilename=opsview-viewer-amd64-installer
Compression=lzma2
SolidCompression=yes
PrivilegesRequired=lowest
UninstallDisplayIcon={app}\opsview-viewer.exe
WizardStyle=modern
SetupIconFile=native\opsview.ico
CloseApplications=yes
RestartApplications=no

[Files]
Source: "build\bin\opsview-viewer.exe"; DestDir: "{app}"; Flags: ignoreversion
Source: "build\bin\opsview-ui.exe"; DestDir: "{app}"; Flags: ignoreversion
Source: "build\bin\licenses\*"; DestDir: "{app}\licenses"; Flags: ignoreversion

[Icons]
Name: "{group}\OpsView"; Filename: "{app}\opsview-viewer.exe"

[Run]
Filename: "{app}\opsview-viewer.exe"; Description: "OpsView 실행"; Flags: nowait postinstall skipifsilent
