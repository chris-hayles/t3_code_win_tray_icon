; T3 Serve Tray installer (NSIS 3, Unicode, per-user)

Unicode true
RequestExecutionLevel user

!include LogicLib.nsh

Name "T3 Serve Tray"
Icon "..\internal\assets\tray.ico"
UninstallIcon "..\internal\assets\tray.ico"
OutFile "..\dist\T3ServeTray-setup.exe"
InstallDir "$LOCALAPPDATA\Programs\T3ServeTray"
InstallDirRegKey HKCU "Software\T3ServeTray" "InstallDir"

Var TrayWasRunning

; Close a running tray started from $INSTDIR so its exe can be replaced.
; The tray's hidden systray window handles WM_CLOSE like Exit: it stops the
; server it started and quits. Other apps share the "SystrayClass" window
; class, so only a window whose process image is $INSTDIR\t3tray.exe is closed.
!macro CLOSE_TRAY_FUNC UN
Function ${UN}CloseRunningTray
  StrCpy $TrayWasRunning 0
  ${Do}
    StrCpy $R0 0
    StrCpy $R5 0
    ${Do}
      System::Call 'user32::FindWindowExW(p 0, p R0, w "SystrayClass", p 0) p .R0'
      ${If} $R0 = 0
        ${Break}
      ${EndIf}
      System::Call 'user32::GetWindowThreadProcessId(p R0, *i .R1)'
      ; SYNCHRONIZE | PROCESS_QUERY_LIMITED_INFORMATION
      System::Call 'kernel32::OpenProcess(i 0x00101000, i 0, i R1) p .R2'
      ${If} $R2 = 0
        ${Continue}
      ${EndIf}
      System::Call 'kernel32::QueryFullProcessImageNameW(p R2, i 0, w .R3, *i ${NSIS_MAX_STRLEN}) i .R4'
      ${If} $R4 <> 0
      ${AndIf} $R3 == "$INSTDIR\t3tray.exe"
        StrCpy $TrayWasRunning 1
        DetailPrint "Closing T3 Serve Tray..."
        System::Call 'user32::PostMessageW(p R0, i 0x0010, p 0, p 0)'
        ; Wait up to 30 seconds for the tray to stop its server and exit.
        System::Call 'kernel32::WaitForSingleObject(p R2, i 30000) i .R4'
        ${If} $R4 <> 0
          StrCpy $R5 1
        ${EndIf}
        ; The window list changed; start the search again.
        StrCpy $R0 0
      ${EndIf}
      System::Call 'kernel32::CloseHandle(p R2)'
    ${Loop}
    ${If} $R5 = 0
      ${Break}
    ${EndIf}
    MessageBox MB_RETRYCANCEL|MB_ICONEXCLAMATION "T3 Serve Tray is still running. Choose Exit from its tray menu, then click Retry." /SD IDCANCEL IDRETRY +2
    Abort
  ${Loop}
FunctionEnd
!macroend
!insertmacro CLOSE_TRAY_FUNC ""
!insertmacro CLOSE_TRAY_FUNC "un."

Function .onInit
  SetShellVarContext current
FunctionEnd

Function un.onInit
  SetShellVarContext current
FunctionEnd

Page directory
Page instfiles

UninstPage uninstConfirm
UninstPage instfiles

Section "Install"
  SetShellVarContext current
  SetOutPath "$INSTDIR"
  Call CloseRunningTray
  File "..\dist\t3tray.exe"

  WriteRegStr HKCU "Software\T3ServeTray" "InstallDir" "$INSTDIR"
  WriteUninstaller "$INSTDIR\Uninstall.exe"

  CreateDirectory "$SMPROGRAMS\T3 Serve Tray"
  CreateShortcut "$SMPROGRAMS\T3 Serve Tray\T3 Serve Tray.lnk" "$INSTDIR\t3tray.exe"
  CreateShortcut "$SMPROGRAMS\T3 Serve Tray\Uninstall T3 Serve Tray.lnk" "$INSTDIR\Uninstall.exe"
  CreateShortcut "$SMSTARTUP\T3 Serve Tray.lnk" "$INSTDIR\t3tray.exe"

  ${If} $TrayWasRunning = 1
    Exec '"$INSTDIR\t3tray.exe"'
  ${EndIf}
SectionEnd

Section "Uninstall"
  SetShellVarContext current
  Call un.CloseRunningTray
  Delete "$SMSTARTUP\T3 Serve Tray.lnk"
  Delete "$SMPROGRAMS\T3 Serve Tray\T3 Serve Tray.lnk"
  Delete "$SMPROGRAMS\T3 Serve Tray\Uninstall T3 Serve Tray.lnk"
  RMDir "$SMPROGRAMS\T3 Serve Tray"

  Delete "$INSTDIR\t3tray.exe"
  Delete "$INSTDIR\Uninstall.exe"
  RMDir "$INSTDIR"

  DeleteRegKey HKCU "Software\T3ServeTray"
SectionEnd
