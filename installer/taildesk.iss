; =====================================================================
;  Bộ cài TailDesk Host cho Windows 10/11 (64-bit) – Inno Setup 6.3+
;  Build:  iscc installer\taildesk.iss            (bản tải FFmpeg khi cài)
;          iscc /DOFFLINE installer\taildesk.iss  (bản kèm sẵn FFmpeg, không cần mạng)
; =====================================================================

#define AppName      "TailDesk"
#define AppVersion   GetEnv("TAILDESK_VERSION") == "" ? "1.4.1" : GetEnv("TAILDESK_VERSION")
#define AppPublisher "TailDesk"
#define AppExe       "taildesk.exe"
#define TaskName     "TailDesk Host"
#define FwRule       "TailDesk Host"
; Địa chỉ được phép qua tường lửa: mạng nội bộ + dải Tailscale (IPv4/IPv6)
#define FwRemote     "LocalSubnet,10.0.0.0/8,172.16.0.0/12,192.168.0.0/16,100.64.0.0/10,fd7a:115c:a1e0::/48"
; FFmpeg ≥ 8.0 (cần ddagrab + RTP cho AV1). Thử lần lượt: nhánh phát hành mới → master.
#define FFBase       "https://github.com/BtbN/FFmpeg-Builds/releases/download/latest/"
#define FFmpegUrls   "ffmpeg-n8.1-latest-win64-gpl-8.1.zip|ffmpeg-n9.0-latest-win64-gpl-9.0.zip|ffmpeg-n8.0-latest-win64-gpl-8.0.zip|ffmpeg-master-latest-win64-gpl.zip"
#define TailscaleUrl "https://pkgs.tailscale.com/stable/tailscale-setup-latest-amd64.msi"
#define ViGEmUrl     "https://github.com/nefarius/ViGEmBus/releases/download/v1.22.0/ViGEmBus_1.22.0_x64_x86_arm64.exe"
#define ParsecVddUrl "https://builds.parsec.app/vdd/parsec-vdd-0.45.0.0.exe"
#define VBCableBase  "https://download.vb-audio.com/Download_CABLE/"
#define VBCableZips  "VBCABLE_Driver_Pack45.zip|VBCABLE_Driver_Pack43.zip"

[Setup]
AppId={{8C1E4F7A-3B2D-4E8F-9A61-5D7C0B2E9F14}
AppName={#AppName}
AppVersion={#AppVersion}
AppVerName={#AppName} {#AppVersion}
AppPublisher={#AppPublisher}
DefaultDirName={autopf}\TailDesk
DefaultGroupName=TailDesk
DisableProgramGroupPage=yes
OutputDir=..\dist
#ifdef OFFLINE
OutputBaseFilename=TailDesk-Setup-{#AppVersion}-offline
#else
OutputBaseFilename=TailDesk-Setup-{#AppVersion}
#endif
SetupIconFile=..\host\assets\taildesk.ico
UninstallDisplayIcon={app}\taildesk.ico
UninstallDisplayName={#AppName} – Điều khiển máy tính từ xa
Compression=lzma2/ultra64
SolidCompression=yes
WizardStyle=modern
PrivilegesRequired=admin
ArchitecturesAllowed=x64compatible
ArchitecturesInstallIn64BitMode=x64compatible
MinVersion=10.0.17763
CloseApplications=no
RestartApplications=no
SetupLogging=yes
VersionInfoVersion={#AppVersion}
VersionInfoDescription=TailDesk Host Setup

[Languages]
#ifexist "Vietnamese.isl"
Name: "vi"; MessagesFile: "Vietnamese.isl"
#endif
Name: "en"; MessagesFile: "compiler:Default.isl"

[CustomMessages]
TaskAutostart=Tự chạy TailDesk khi đăng nhập Windows (khuyên dùng)
TaskService=Dịch vụ TailDesk: thấy và điều khiển được cả màn hình khoá, hộp thoại xin quyền (UAC) và cửa sổ quyền quản trị
StepService=Đang cài dịch vụ TailDesk…
TaskTailscale=Tải và cài Tailscale (để kết nối khi ở ngoài mạng nhà/công ty)
TaskDesktop=Tạo biểu tượng ngoài màn hình Desktop
TaskDesktopClient=Tạo biểu tượng "Kết nối tới máy khác" ngoài Desktop
TaskGamepad=Tay cầm chơi game: cài driver ViGEmBus (tay cầm trên điện thoại thành tay cầm Xbox)
TaskVCam=Camera ảo: dùng camera của điện thoại/máy tính bảng làm webcam cho máy này
TaskVMic=Micro ảo: tải và cài VB-CABLE (miễn phí, có hỏi xác nhận cài driver)
TaskVDisplay=Màn hình ảo: dùng điện thoại/máy tính bảng/PC khác làm màn hình phụ (Parsec Virtual Display Driver)
StepVDisplay=Đang cài driver màn hình ảo…
GroupExtra=Tính năng thêm:
StepGamepad=Đang cài driver tay cầm ViGEmBus…
StepVMic=Đang cài micro ảo VB-CABLE (hãy bấm "Install" nếu Windows hỏi)…
GroupOptions=Tuỳ chọn:
DlFFmpeg=Đang tải FFmpeg (bộ mã hoá video, khoảng 150 MB)…
DlTailscale=Đang tải Tailscale…
StepFFmpeg=Đang giải nén FFmpeg…
StepTailscale=Đang cài Tailscale…
StepFirewall=Đang cấu hình tường lửa (chỉ cho phép LAN và Tailscale)…
StepTask=Đang đăng ký tự chạy khi đăng nhập…
RunApp=Mở TailDesk ngay
RunTailscale=Mở Tailscale để đăng nhập
AskRemoveData=Xoá luôn cài đặt và danh sách thiết bị đã ghép nối của TailDesk?%n%nChọn "No/Không" nếu bạn định cài lại sau.
FFmpegFail=Không tải được FFmpeg. Kiểm tra kết nối Internet rồi chạy lại bộ cài.%n%nHoặc dùng bản cài "offline".
TailscaleNote=Tailscale vẫn được giữ lại. Nếu muốn gỡ, vào Settings → Apps → Tailscale.

[Tasks]
Name: "autostart"; Description: "{cm:TaskAutostart}"; GroupDescription: "{cm:GroupOptions}"
Name: "service"; Description: "{cm:TaskService}"; GroupDescription: "{cm:GroupOptions}"
Name: "tailscale"; Description: "{cm:TaskTailscale}"; GroupDescription: "{cm:GroupOptions}"; Check: not TailscaleInstalled
Name: "desktopicon"; Description: "{cm:TaskDesktop}"; GroupDescription: "{cm:GroupOptions}"; Flags: unchecked
Name: "desktopclient"; Description: "{cm:TaskDesktopClient}"; GroupDescription: "{cm:GroupOptions}"; Flags: unchecked
Name: "gamepad"; Description: "{cm:TaskGamepad}"; GroupDescription: "{cm:GroupExtra}"; Check: not ViGEmInstalled
Name: "vcam"; Description: "{cm:TaskVCam}"; GroupDescription: "{cm:GroupExtra}"
Name: "vdisplay"; Description: "{cm:TaskVDisplay}"; GroupDescription: "{cm:GroupExtra}"
Name: "vmic"; Description: "{cm:TaskVMic}"; GroupDescription: "{cm:GroupExtra}"; Flags: unchecked; Check: not VBCableInstalled

[Files]
Source: "..\dist\host\taildesk.exe"; DestDir: "{app}"; Flags: ignoreversion
Source: "..\host\assets\taildesk.ico"; DestDir: "{app}"; Flags: ignoreversion
Source: "..\dist\host\ViGEmClient.dll"; DestDir: "{app}"; Flags: ignoreversion skipifsourcedoesntexist
Source: "..\dist\host\softcam.dll"; DestDir: "{app}"; Flags: ignoreversion skipifsourcedoesntexist
; Thư viện chạy Visual C++ mà softcam.dll cần (để máy chưa cài VC++ Redistributable vẫn dùng được camera ảo)
Source: "..\dist\host\vcruntime140.dll"; DestDir: "{app}"; Flags: ignoreversion skipifsourcedoesntexist
Source: "..\dist\host\vcruntime140_1.dll"; DestDir: "{app}"; Flags: ignoreversion skipifsourcedoesntexist
Source: "..\dist\host\msvcp140.dll"; DestDir: "{app}"; Flags: ignoreversion skipifsourcedoesntexist
Source: "..\web\*"; DestDir: "{app}\web"; Flags: ignoreversion recursesubdirs createallsubdirs
Source: "..\LICENSE.txt"; DestDir: "{app}"; Flags: ignoreversion skipifsourcedoesntexist
#ifdef OFFLINE
Source: "..\dist\ffmpeg\ffmpeg.exe"; DestDir: "{app}\ffmpeg\bin"; Flags: ignoreversion
#endif

[Icons]
Name: "{autoprograms}\TailDesk"; Filename: "{app}\{#AppExe}"; Parameters: "--open"; IconFilename: "{app}\taildesk.ico"
Name: "{autoprograms}\TailDesk - Kết nối tới máy khác"; Filename: "{app}\{#AppExe}"; Parameters: "--client"; IconFilename: "{app}\taildesk.ico"; Comment: "Điều khiển một máy tính khác đang chạy TailDesk"
; Hai lối tắt dưới đây để TailDesk (chạy quyền Admin) mở cửa sổ bằng quyền người dùng thường.
Name: "{app}\TailDesk Admin"; Filename: "{app}\{#AppExe}"; Parameters: "--open"; IconFilename: "{app}\taildesk.ico"
Name: "{app}\TailDesk Client"; Filename: "{app}\{#AppExe}"; Parameters: "--client"; IconFilename: "{app}\taildesk.ico"
Name: "{autodesktop}\TailDesk"; Filename: "{app}\{#AppExe}"; Parameters: "--open"; IconFilename: "{app}\taildesk.ico"; Tasks: desktopicon
Name: "{autodesktop}\TailDesk - Kết nối tới máy khác"; Filename: "{app}\{#AppExe}"; Parameters: "--client"; IconFilename: "{app}\taildesk.ico"; Tasks: desktopclient

[Run]
Filename: "{app}\{#AppExe}"; Parameters: "--open"; Description: "{cm:RunApp}"; Flags: postinstall nowait skipifsilent
Filename: "{autopf}\Tailscale\tailscale-ipn.exe"; Description: "{cm:RunTailscale}"; Flags: postinstall nowait skipifsilent unchecked runasoriginaluser skipifdoesntexist; Check: not TailscaleRunning

[UninstallRun]
Filename: "{app}\{#AppExe}"; Parameters: "-remove-service"; Flags: runhidden; RunOnceId: "DelService"
Filename: "{sys}\taskkill.exe"; Parameters: "/F /IM {#AppExe}"; Flags: runhidden; RunOnceId: "KillApp"
Filename: "{sys}\regsvr32.exe"; Parameters: "/u /s ""{app}\softcam.dll"""; Flags: runhidden; RunOnceId: "UnregCam"
Filename: "{sys}\schtasks.exe"; Parameters: "/Delete /TN ""{#TaskName}"" /F"; Flags: runhidden; RunOnceId: "DelTask"
Filename: "{sys}\netsh.exe"; Parameters: "advfirewall firewall delete rule name=""{#FwRule}"""; Flags: runhidden; RunOnceId: "DelFw"
Filename: "{sys}\netsh.exe"; Parameters: "advfirewall firewall delete rule name=""{#FwRule} Direct"""; Flags: runhidden; RunOnceId: "DelFwDirect"

[UninstallDelete]
Type: filesandordirs; Name: "{app}\ffmpeg"
Type: filesandordirs; Name: "{app}\web"
Type: dirifempty; Name: "{app}"

[Code]
var
  DownloadPage: TDownloadWizardPage;

function TailscaleExe: String;
begin
  Result := ExpandConstant('{autopf}\Tailscale\tailscale.exe');
end;

function TailscaleInstalled: Boolean;
begin
  Result := FileExists(TailscaleExe);
end;

function TailscaleRunning: Boolean;
var
  Code: Integer;
begin
  Result := False;
  if TailscaleInstalled then
    if Exec(TailscaleExe, 'status', '', SW_HIDE, ewWaitUntilTerminated, Code) then
      Result := (Code = 0);
end;

function ViGEmInstalled: Boolean;
begin
  Result := RegKeyExists(HKLM, 'SYSTEM\CurrentControlSet\Services\ViGEmBus');
end;

function VBCableInstalled: Boolean;
begin
  Result := RegKeyExists(HKLM, 'SYSTEM\CurrentControlSet\Services\VBAudioVACMME');
end;

function FFmpegPresent: Boolean;
begin
  Result := FileExists(ExpandConstant('{app}\ffmpeg\bin\ffmpeg.exe'));
end;

function OnDownloadProgress(const Url, FileName: String; const Progress, ProgressMax: Int64): Boolean;
begin
  Result := True;
end;

procedure InitializeWizard;
begin
  DownloadPage := CreateDownloadPage(SetupMessage(msgWizardPreparing), SetupMessage(msgPreparingDesc), @OnDownloadProgress);
end;

function RunHidden(const Exe, Params: String): Integer;
var
  Code: Integer;
begin
  if not Exec(Exe, Params, '', SW_HIDE, ewWaitUntilTerminated, Code) then
    Code := -1;
  Result := Code;
  Log(Format('Chạy %s %s -> %d', [Exe, Params, Code]));
end;

// Dừng bản đang chạy trước khi ghi đè (nâng cấp).
// Thư viện đang bị một ứng dụng khác giữ (Chrome, Zoom, Teams… đã mở camera ảo) thì Windows không cho xoá
// hay ghi đè, nhưng vẫn cho ĐỔI TÊN. Đổi tên file cũ để bản mới chép vào được; ứng dụng kia dùng tiếp bản
// cũ cho tới khi đóng. File cũ được dọn ở lần cài sau.
procedure FreeLockedFile(const Name: String);
var
  Path, Old: String;
  FindRec: TFindRec;
begin
  Path := ExpandConstant('{app}\') + Name;
  if FindFirst(Path + '.old*', FindRec) then
  begin
    try
      repeat
        DeleteFile(ExpandConstant('{app}\') + FindRec.Name);
      until not FindNext(FindRec);
    finally
      FindClose(FindRec);
    end;
  end;
  if not FileExists(Path) then exit;
  if DeleteFile(Path) then exit;
  Old := Path + '.old' + GetDateTimeString('hhnnss', #0, #0);
  if RenameFile(Path, Old) then
    RestartReplace(Old, '');  // xoá hẳn file cũ ở lần khởi động lại Windows kế tiếp
end;

function PrepareToInstall(var NeedsRestart: Boolean): String;
begin
  // Dừng dịch vụ trước (nếu có), kẻo nó chạy lại TailDesk ngay sau khi bị tắt và giữ file trong lúc chép bản mới.
  RunHidden(ExpandConstant('{sys}\sc.exe'), 'stop TailDeskService');
  Sleep(1500);
  RunHidden(ExpandConstant('{sys}\taskkill.exe'), '/F /IM {#AppExe}');
  Sleep(600);
  FreeLockedFile('softcam.dll');
  FreeLockedFile('vcruntime140.dll');
  FreeLockedFile('vcruntime140_1.dll');
  FreeLockedFile('msvcp140.dll');
  FreeLockedFile('ViGEmClient.dll');
  Sleep(500);
  Result := '';
end;

function WingetExe: String;
begin
  Result := ExpandConstant('{localappdata}\Microsoft\WindowsApps\winget.exe');
end;

function TryDownload(const Url, Name: String): Boolean;
begin
  DownloadPage.Clear;
  DownloadPage.Add(Url, Name, '');
  try
    DownloadPage.Download;
    Result := True;
  except
    Log('Tải thất bại: ' + Url + ' – ' + GetExceptionMessage);
    Result := False;
  end;
end;

// Tải các thành phần cần thiết khi bấm "Install".
function NextButtonClick(CurPageID: Integer): Boolean;
var
  NeedFF, NeedTsMsi, Ok: Boolean;
  Urls, U: String;
  P: Integer;
begin
  Result := True;
  if CurPageID <> wpReady then Exit;
#ifdef OFFLINE
  NeedFF := False;
#else
  // Khi cập nhật phiên bản mới: giữ nguyên FFmpeg đã có, không tải lại.
  NeedFF := not FFmpegPresent;
#endif
  // Ưu tiên cài Tailscale bằng winget; chỉ tải MSI khi máy không có winget.
  NeedTsMsi := WizardIsTaskSelected('tailscale') and not FileExists(WingetExe);
  if not NeedFF and not NeedTsMsi and not WizardIsTaskSelected('gamepad') and not WizardIsTaskSelected('vmic') and not WizardIsTaskSelected('vdisplay') then Exit;

  DownloadPage.Show;
  try
    if NeedFF then
    begin
      Ok := False;
      Urls := '{#FFmpegUrls}' + '|';
      while (not Ok) and (Length(Urls) > 0) do
      begin
        P := Pos('|', Urls);
        U := Copy(Urls, 1, P - 1);
        Delete(Urls, 1, P);
        if U <> '' then
          Ok := TryDownload('{#FFBase}' + U, 'ffmpeg.zip');
      end;
      if not Ok then
      begin
        SuppressibleMsgBox(CustomMessage('FFmpegFail'), mbError, MB_OK, IDOK);
        Result := False;
        Exit;
      end;
    end;
    if NeedTsMsi then
      TryDownload('{#TailscaleUrl}', 'tailscale.msi');
    if WizardIsTaskSelected('gamepad') then
      TryDownload('{#ViGEmUrl}', 'vigembus.exe');
    if WizardIsTaskSelected('vdisplay') then
      TryDownload('{#ParsecVddUrl}', 'parsec-vdd.exe');
    if WizardIsTaskSelected('vmic') then
    begin
      Urls := '{#VBCableZips}' + '|';
      Ok := False;
      while (not Ok) and (Length(Urls) > 0) do
      begin
        P := Pos('|', Urls);
        U := Copy(Urls, 1, P - 1);
        Delete(Urls, 1, P);
        if U <> '' then
          Ok := TryDownload('{#VBCableBase}' + U, 'vbcable.zip');
      end;
    end;
  finally
    DownloadPage.Hide;
  end;
end;

procedure ExtractFFmpeg;
var
  Zip, Tmp, Dest, Ps: String;
begin
  Zip := ExpandConstant('{tmp}\ffmpeg.zip');
  if not FileExists(Zip) then Exit;
  WizardForm.StatusLabel.Caption := CustomMessage('StepFFmpeg');
  Tmp := ExpandConstant('{tmp}\ffx');
  Dest := ExpandConstant('{app}\ffmpeg\bin');
  ForceDirectories(Dest);
  Ps := '-NoProfile -ExecutionPolicy Bypass -Command "$ErrorActionPreference=''Stop'';' +
        'Expand-Archive -LiteralPath ''' + Zip + ''' -DestinationPath ''' + Tmp + ''' -Force;' +
        '$f=Get-ChildItem -LiteralPath ''' + Tmp + ''' -Recurse -Filter ffmpeg.exe | Select-Object -First 1;' +
        'Copy-Item -LiteralPath $f.FullName -Destination ''' + Dest + ''' -Force"';
  RunHidden(ExpandConstant('{sys}\WindowsPowerShell\v1.0\powershell.exe'), Ps);
end;

procedure InstallTailscale;
var
  Msi: String;
  P: Integer;
begin
  if not WizardIsTaskSelected('tailscale') or TailscaleInstalled then Exit;
  WizardForm.StatusLabel.Caption := CustomMessage('StepTailscale');
  if FileExists(WingetExe) then
    RunHidden(WingetExe, 'install -e --id Tailscale.Tailscale --silent --accept-package-agreements --accept-source-agreements --disable-interactivity');
  Msi := ExpandConstant('{tmp}\tailscale.msi');
  if not TailscaleInstalled and FileExists(Msi) then
    RunHidden(ExpandConstant('{sys}\msiexec.exe'), '/i "' + Msi + '" /passive /norestart');
  if not TailscaleInstalled then
    // Không cài tự động được: mở trang tải chính thức để người dùng tự cài.
    ShellExecAsOriginalUser('open', 'https://tailscale.com/download/windows', '', '', SW_SHOWNORMAL, ewNoWait, P);
end;

procedure InstallExtras;
var
  F, Tmp, Ps: String;
  Code: Integer;
begin
  F := ExpandConstant('{tmp}\vigembus.exe');
  if WizardIsTaskSelected('gamepad') and FileExists(F) then
  begin
    WizardForm.StatusLabel.Caption := CustomMessage('StepGamepad');
    RunHidden(F, '/exenoui /qn /norestart');
  end;
  if WizardIsTaskSelected('vcam') and FileExists(ExpandConstant('{app}\softcam.dll')) then
    RunHidden(ExpandConstant('{sys}\regsvr32.exe'), '/s "' + ExpandConstant('{app}\softcam.dll') + '"');
  F := ExpandConstant('{tmp}\parsec-vdd.exe');
  if WizardIsTaskSelected('vdisplay') and FileExists(F) then
  begin
    WizardForm.StatusLabel.Caption := CustomMessage('StepVDisplay');
    RunHidden(F, '/S');
  end;
  F := ExpandConstant('{tmp}\vbcable.zip');
  if WizardIsTaskSelected('vmic') and FileExists(F) then
  begin
    WizardForm.StatusLabel.Caption := CustomMessage('StepVMic');
    Tmp := ExpandConstant('{tmp}\vbc');
    Ps := '-NoProfile -ExecutionPolicy Bypass -Command "Expand-Archive -LiteralPath ''' + F + ''' -DestinationPath ''' + Tmp + ''' -Force"';
    RunHidden(ExpandConstant('{sys}\WindowsPowerShell\v1.0\powershell.exe'), Ps);
    // Windows sẽ hỏi xác nhận cài driver: cửa sổ phải hiện để người dùng bấm "Install".
    Exec(Tmp + '\VBCABLE_Setup_x64.exe', '-i -h', Tmp, SW_SHOW, ewWaitUntilTerminated, Code);
    Log('VB-CABLE setup -> ' + IntToStr(Code));
  end;
end;

procedure SetupFirewall;
var
  Netsh, App: String;
begin
  WizardForm.StatusLabel.Caption := CustomMessage('StepFirewall');
  Netsh := ExpandConstant('{sys}\netsh.exe');
  App := ExpandConstant('{app}\{#AppExe}');
  RunHidden(Netsh, 'advfirewall firewall delete rule name="{#FwRule}"');
  RunHidden(Netsh, 'advfirewall firewall add rule name="{#FwRule}" dir=in action=allow program="' + App + '" protocol=TCP localport=4199 remoteip={#FwRemote} profile=any enable=yes');
  RunHidden(Netsh, 'advfirewall firewall add rule name="{#FwRule}" dir=in action=allow program="' + App + '" protocol=UDP localport=4198 remoteip={#FwRemote} profile=any enable=yes');
  // Đường truyền trực tiếp qua Internet (khi Tailscale phải đi vòng): chỉ UDP của TailDesk, nơi mọi gói đều phải qua bước
  // xác thực và mã hoá của phiên đã bắt tay trong Tailscale. Cổng web/điều khiển (TCP 4199) vẫn chỉ mở cho LAN và Tailscale.
  RunHidden(Netsh, 'advfirewall firewall delete rule name="{#FwRule} Direct"');
  RunHidden(Netsh, 'advfirewall firewall add rule name="{#FwRule} Direct" dir=in action=allow program="' + App + '" protocol=UDP profile=any enable=yes');
end;

procedure SetupAutostart;
var
  Schtasks: String;
begin
  Schtasks := ExpandConstant('{sys}\schtasks.exe');
  RunHidden(Schtasks, '/Delete /TN "{#TaskName}" /F');
  if WizardIsTaskSelected('autostart') then
  begin
    WizardForm.StatusLabel.Caption := CustomMessage('StepTask');
    // Chạy với quyền cao nhất để điều khiển được cả cửa sổ cần quyền Admin (Task Manager, bộ cài…).
    RunHidden(Schtasks, '/Create /TN "{#TaskName}" /TR "\"' + ExpandConstant('{app}\{#AppExe}') + '\" -autostart" /SC ONLOGON /RU "' +
      GetUserNameString + '" /IT /RL HIGHEST /F');
  end;
end;

// Dịch vụ TailDesk: chạy TailDesk bằng quyền hệ thống trong phiên người dùng (màn hình khoá, UAC, cửa sổ quyền quản trị).
// Bỏ chọn thì gỡ dịch vụ, TailDesk chạy như trước.
procedure SetupService;
var
  App: String;
begin
  App := ExpandConstant('{app}\{#AppExe}');
  if WizardIsTaskSelected('service') then
  begin
    WizardForm.StatusLabel.Caption := CustomMessage('StepService');
    RunHidden(App, '-install-service');
  end
  else
    RunHidden(App, '-remove-service');
end;

procedure CurStepChanged(CurStep: TSetupStep);
begin
  if CurStep = ssPostInstall then
  begin
    ExtractFFmpeg;
    InstallTailscale;
    InstallExtras;
    SetupFirewall;
    SetupAutostart;
    SetupService;
  end;
end;

procedure CurUninstallStepChanged(CurUninstallStep: TUninstallStep);
var
  DataDir: String;
begin
  if CurUninstallStep = usPostUninstall then
  begin
    DataDir := ExpandConstant('{userappdata}\TailDesk');
    if DirExists(DataDir) then
      if SuppressibleMsgBox(CustomMessage('AskRemoveData'), mbConfirmation, MB_YESNO, IDNO) = IDYES then
      begin
        DelTree(DataDir, True, True, True);
        // Danh sách máy và mã truy cập của cửa sổ "Kết nối tới máy khác"
        DelTree(ExpandConstant('{localappdata}\TailDesk'), True, True, True);
      end;
    if FileExists(TailscaleExe) and not UninstallSilent then
      MsgBox(CustomMessage('TailscaleNote'), mbInformation, MB_OK);
  end;
end;
