#define AppName "Musicano"
#define AppVersion "0.1.0"
#ifndef SourceRoot
  #define SourceRoot "..\..\client\build\windows\x64\runner\Release"
#endif

[Setup]
AppId=Musicano
AppName={#AppName}
AppVersion={#AppVersion}
DefaultDirName={localappdata}\Programs\Musicano
PrivilegesRequired=lowest
ArchitecturesAllowed=x64compatible
ArchitecturesInstallIn64BitMode=x64compatible
OutputDir=..\..\dist
OutputBaseFilename=Musicano-Setup-x64
Compression=lzma2
SolidCompression=yes

[Files]
Source: "{#SourceRoot}\*"; DestDir: "{app}"; Flags: ignoreversion recursesubdirs createallsubdirs

[Icons]
Name: "{autoprograms}\Musicano"; Filename: "{app}\musicano.exe"
