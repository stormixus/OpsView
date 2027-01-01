[Setup]
AppName=OpsView
AppVersion={#MyAppVersion}
DefaultDirName={localappdata}\Programs\OpsView
DisableProgramGroupPage=yes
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
Source: "build\bin\opsview-video.dll"; DestDir: "{app}"; Flags: ignoreversion
Source: "build\bin\licenses\*"; DestDir: "{app}\licenses"; Flags: ignoreversion
Source: "build\bin\vcruntime140.dll"; DestDir: "{app}"; Flags: ignoreversion skipifsourcedoesntexist

[InstallDelete]
Type: files; Name: "{userprograms}\OpsView\OpsView.lnk"
Type: dirifempty; Name: "{userprograms}\OpsView"

[Icons]
Name: "{userprograms}\OpsView"; Filename: "{app}\opsview-viewer.exe"

[Run]
Filename: "{app}\opsview-viewer.exe"; Flags: nowait; Check: ViewerUpdate
Filename: "{app}\opsview-viewer.exe"; Description: "OpsView 실행"; Flags: nowait postinstall skipifsilent

[Code]
function ViewerUpdate: Boolean;
begin
  Result := WizardSilent and (ExpandConstant('{param:OPSVIEWUPDATE|0}') = '1');
end;

procedure CurStepChanged(CurStep: TSetupStep);
var
  Link: String;
  Shell, Shortcut: Variant;
begin
  if CurStep <> ssPostInstall then Exit;
  Link := ExpandConstant('{userprograms}\opsview-viewer.lnk');
  if not FileExists(Link) then Exit;
  try
    Shell := CreateOleObject('WScript.Shell');
    Shortcut := Shell.CreateShortcut(Link);
    if CompareText(Shortcut.TargetPath, ExpandConstant('{app}\opsview-viewer.exe')) = 0 then
      DeleteFile(Link);
  except
    Log(GetExceptionMessage);
  end;
end;
