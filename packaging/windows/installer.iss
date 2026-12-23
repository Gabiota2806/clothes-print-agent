#ifndef AppVersion
  #define AppVersion "0.1.0"
#endif
#ifndef BinaryPath
  #define BinaryPath "..\..\dist\clothes-print-agent-windows-amd64.exe"
#endif
#ifndef SumatraPath
  #define SumatraPath "..\..\dist\tools\SumatraPDF.exe"
#endif
#ifndef IconPath
  #define IconPath "..\..\internal\tray\assets\icon.ico"
#endif
#ifndef OutputDir
  #define OutputDir "..\..\dist"
#endif
#ifndef OutputBaseFilename
  #define OutputBaseFilename "clothes-print-agent-windows-amd64-setup"
#endif

[Setup]
AppId={{7B6E3C8D-9A42-4F5A-B3F1-2C8E4D91A601}
AppName=Clothes Print Agent
AppVersion={#AppVersion}
AppPublisher=VGM Clothes
AppPublisherURL=https://vgmclothes.com
AppSupportURL=https://github.com/Gabiota2806/clothes-print-agent
AppUpdatesURL=https://github.com/Gabiota2806/clothes-print-agent/releases
DefaultDirName={localappdata}\ClothesPrintAgent
DefaultGroupName=Clothes Print Agent
DisableProgramGroupPage=yes
PrivilegesRequired=lowest
ArchitecturesAllowed=x64compatible
ArchitecturesInstallIn64BitMode=x64compatible
AppMutex=ClothesPrintAgentSingleInstanceMutex
CloseApplications=force
RestartApplications=no
SetupIconFile={#IconPath}
UninstallDisplayIcon={app}\clothes-print-agent.exe
OutputDir={#OutputDir}
OutputBaseFilename={#OutputBaseFilename}
Compression=lzma2/ultra64
SolidCompression=yes
WizardStyle=modern

[Languages]
Name: "spanish"; MessagesFile: "compiler:Languages\Spanish.isl"
Name: "english"; MessagesFile: "compiler:Default.isl"

[Tasks]
Name: "autostart"; Description: "{cm:AutoStartProgram,Clothes Print Agent}"; GroupDescription: "{cm:AdditionalIcons}"

[Files]
Source: "{#BinaryPath}"; DestDir: "{app}"; DestName: "clothes-print-agent.exe"; Flags: ignoreversion
Source: "{#SumatraPath}"; DestDir: "{app}\tools"; DestName: "SumatraPDF.exe"; Flags: ignoreversion
Source: "SUMATRAPDF-LICENSE.txt"; DestDir: "{app}\tools"; Flags: ignoreversion

[Icons]
Name: "{autoprograms}\Clothes Print Agent"; Filename: "{app}\clothes-print-agent.exe"

[Registry]
Root: HKCU; Subkey: "Software\Microsoft\Windows\CurrentVersion\Run"; ValueType: string; ValueName: "ClothesPrintAgent"; ValueData: """{app}\clothes-print-agent.exe"""; Flags: uninsdeletevalue; Tasks: autostart

[Run]
Filename: "{app}\clothes-print-agent.exe"; Description: "{cm:LaunchProgram,Clothes Print Agent}"; Flags: nowait postinstall skipifsilent
