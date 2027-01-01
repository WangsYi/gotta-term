; The installer's own NSIS additions (mygo.json: windows.installerInclude).

; An earlier build shipped the icon's sources and the script that draws
; them: they sat in the resources folder, which is copied whole, so every
; install carried icon.svg, icon-dev.svg and icon_gen.py. They are not
; part of the app -- the icon is compiled into the executable -- and an
; update should not leave them behind.
;
; The same goes for a conpty cache written into the install folder by an
; old build; that cache lives in %LOCALAPPDATA%\gotta now.
!macro gottaDropStray
  Delete "$INSTDIR\icon.svg"
  Delete "$INSTDIR\icon-dev.svg"
  Delete "$INSTDIR\icon.png"
  Delete "$INSTDIR\icon-dev.png"
  Delete "$INSTDIR\icon_gen.py"
  RMDir /r "$INSTDIR\gotta"
!macroend

; 0.1.6–0.1.8 briefly used org.gotta-term.gotta as the uninstall key,
; which made Windows list the same install beside com.example.gotta.
!macro gottaDropLegacyIdentity
  DeleteRegKey HKCU "Software\Microsoft\Windows\CurrentVersion\Uninstall\org.gotta-term.gotta"
!macroend

Var GottaOldExe

!macro gottaStageOldExe
  StrCpy $GottaOldExe ""
  Delete "$INSTDIR\.gotta.exe.old-*"
  IfSilent 0 _gotta_stage_done
  IfFileExists "$INSTDIR\gotta.exe" 0 _gotta_stage_done
  Push $0
  System::Call 'kernel32::GetTickCount() i .r0'
  StrCpy $GottaOldExe "$INSTDIR\.gotta.exe.old-nsis-$0"
  Pop $0
  ClearErrors
  Rename "$INSTDIR\gotta.exe" "$GottaOldExe"
  IfErrors 0 _gotta_stage_done
  StrCpy $GottaOldExe ""
  _gotta_stage_done:
!macroend

!macro gottaFinalizeOldExe
  StrCmp $GottaOldExe "" _gotta_fin_done
  IfFileExists "$INSTDIR\gotta.exe" 0 _gotta_fin_restore
  Delete "$GottaOldExe"
  IfFileExists "$GottaOldExe" 0 +2
  Delete /REBOOTOK "$GottaOldExe"
  Goto _gotta_fin_clear
  _gotta_fin_restore:
  Rename "$GottaOldExe" "$INSTDIR\gotta.exe"
  _gotta_fin_clear:
  StrCpy $GottaOldExe ""
  _gotta_fin_done:
!macroend

!macro customInit
  !insertmacro gottaDropLegacyIdentity
  !insertmacro gottaDropStray
  !insertmacro gottaStageOldExe
!macroend

!macro customInstall
  !insertmacro gottaFinalizeOldExe
!macroend
