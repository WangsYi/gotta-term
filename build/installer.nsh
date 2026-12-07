; The installer's own NSIS additions (mygo.json: windows.installerInclude).
;
; This app carries herdr core beside it, and that core runs as a service:
; it keeps hc.exe open for as long as it is up, and it is expected to --
; the terminals it holds are the whole point, and killing it to install
; an update would end them.
;
; Windows will not let a running executable be deleted or overwritten, but
; it does let it be renamed: the running image keeps the handle it opened,
; and the name is free for the new binary to take. So that is all that is
; done here: hc.exe moves aside to hc.exe.old before the files are
; written, and the core that is running goes on running, off the old file,
; until it is restarted on its own.
;
; Note: upstream MyGo's NSIS CloseApp script checks all running processes
; whose ExecutablePath starts with $INSTDIR and may prompt to close them
; during interactive installs (or stop them on silent updates). Keeping
; these macros still protects against overwriting or deleting an existing
; bundled hc.exe when updating with a baseline installer.

Var gottaMovedCore
Var gottaMovedConptyDll
Var gottaMovedOpenConsole

!macro gottaFreeCore
  StrCpy $gottaMovedCore ""
  StrCpy $gottaMovedConptyDll ""
  StrCpy $gottaMovedOpenConsole ""
  ; $INSTDIR is the folder being installed into. An update has it already
  ; (the app is running from there); a first install has nothing to free.
  ; Older copies are past their use when nothing holds them; a core that
  ; has not restarted since an earlier update is still running from one,
  ; and Windows will not rename onto a name that is in use. So the name
  ; moved to is fresh every time, never the same one twice.
  System::Call 'kernel32::GetTickCount() i .r1'

  StrCpy $0 "$INSTDIR\hc.exe"
  IfFileExists "$0" 0 gottaFreeDll
  Delete "$INSTDIR\hc.exe.old"
  Delete "$INSTDIR\hc.exe.old-*"
  StrCpy $gottaMovedCore "$INSTDIR\hc.exe.old-$1"
  Rename "$0" "$gottaMovedCore"

  gottaFreeDll:
  StrCpy $0 "$INSTDIR\conpty\conpty.dll"
  IfFileExists "$0" 0 gottaFreeOpenConsole
  Delete "$INSTDIR\conpty\conpty.dll.old-*"
  StrCpy $gottaMovedConptyDll "$INSTDIR\conpty\conpty.dll.old-$1"
  Rename "$0" "$gottaMovedConptyDll"

  gottaFreeOpenConsole:
  StrCpy $0 "$INSTDIR\conpty\x64\OpenConsole.exe"
  IfFileExists "$0" 0 gottaFreeDone
  Delete "$INSTDIR\conpty\x64\OpenConsole.exe.old-*"
  StrCpy $gottaMovedOpenConsole "$INSTDIR\conpty\x64\OpenConsole.exe.old-$1"
  Rename "$0" "$gottaMovedOpenConsole"

  gottaFreeDone:
!macroend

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
; Remove that transitional entry during install; the files and the user's
; settings stay put, and the current com.example.gotta entry is rewritten
; with the new version. Do not run the old uninstaller: it would also stop
; the herdr core whose terminals are meant to survive the update.
!macro gottaDropLegacyIdentity
  DeleteRegKey HKCU "Software\Microsoft\Windows\CurrentVersion\Uninstall\org.gotta-term.gotta"
!macroend

!macro customInit
  !insertmacro gottaDropLegacyIdentity
  !insertmacro gottaFreeCore
  !insertmacro gottaDropStray
!macroend

!macro customInstall
  ; If this installer did not bundle hc.exe/conpty (e.g. a baseline build) or
  ; installed elsewhere, restore any files moved aside in customInit so
  ; updating never deletes an existing bundled core.
  StrCmp $gottaMovedCore "" gottaRestoreDll 0
  IfFileExists "$INSTDIR\hc.exe" gottaRestoreDll 0
  IfFileExists "$gottaMovedCore" 0 gottaRestoreDll
  Rename "$gottaMovedCore" "$INSTDIR\hc.exe"

  gottaRestoreDll:
  StrCmp $gottaMovedConptyDll "" gottaRestoreOpenConsole 0
  IfFileExists "$INSTDIR\conpty\conpty.dll" gottaRestoreOpenConsole 0
  IfFileExists "$gottaMovedConptyDll" 0 gottaRestoreOpenConsole
  Rename "$gottaMovedConptyDll" "$INSTDIR\conpty\conpty.dll"

  gottaRestoreOpenConsole:
  StrCmp $gottaMovedOpenConsole "" gottaCleanOld 0
  IfFileExists "$INSTDIR\conpty\x64\OpenConsole.exe" gottaCleanOld 0
  IfFileExists "$gottaMovedOpenConsole" 0 gottaCleanOld
  Rename "$gottaMovedOpenConsole" "$INSTDIR\conpty\x64\OpenConsole.exe"

  gottaCleanOld:
  ; And once the new files are there, the old ones go if the core has let
  ; them go. A file still in use stays until the next update, which is
  ; cheaper than stopping a core that is running terminals.
  Delete "$INSTDIR\hc.exe.old"
  Delete "$INSTDIR\hc.exe.old-*"
  Delete "$INSTDIR\conpty\conpty.dll.old-*"
  Delete "$INSTDIR\conpty\x64\OpenConsole.exe.old-*"
!macroend
