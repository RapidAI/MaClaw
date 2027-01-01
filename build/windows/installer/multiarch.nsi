Unicode true

; build_params.nsh.tmp is written by the local build_win*.bat flows only.
; CI passes every value as /D defines (see the "Create NSIS installer" step
; in .github/workflows/main.yml) and this include has to stay /NONFATAL to
; keep both paths working. NSIS always logs the miss as "warning 7000";
; CI's packaging step filters that exact line from its output instead of
; weakening the local flow's fail-loud behavior.
!include /NONFATAL "build_params.nsh.tmp"
!include "StrFunc.nsh"
${StrRep}

; Browser plugin. The installer detects Chrome and Edge and registers only
; the browsers that are already installed. It does not ask the user to pick
; one, and it does not download a browser. Safari is not part of this Windows
; package. The store update URL is optional; an empty value still registers
; the native-messaging host and says why the extension itself was not registered.
!define COMPANION_BROWSER_EXTENSION_ID "iidkjocaelnacgnadidhbedomegjndjk"
!define COMPANION_BROWSER_HOST_NAME "com.maclaw.companion"
!define COMPANION_CHROME_STORE_UPDATE_URL "https://clients2.google.com/service/update2/crx"
!define COMPANION_EDGE_STORE_UPDATE_URL "https://edge.microsoft.com/extensionwebstorebase/v1/crx"
!ifndef BROWSER_EXT_CHROME_UPDATE_URL
!define BROWSER_EXT_CHROME_UPDATE_URL ""
!endif
!ifndef BROWSER_EXT_EDGE_UPDATE_URL
!define BROWSER_EXT_EDGE_UPDATE_URL ""
!endif

!ifndef INFO_PROJECTNAME
!define INFO_PROJECTNAME "MaClaw"
!endif
!ifndef INFO_COMPANYNAME
    !define INFO_COMPANYNAME "RapidAI"
!endif
!ifndef INFO_PRODUCTNAME
!define INFO_PRODUCTNAME "MaClaw"
!endif
!ifndef INFO_PRODUCTVERSION
    !define INFO_PRODUCTVERSION "5.4.2.9920"
!endif
!ifndef INFO_COPYRIGHT
    !define INFO_COPYRIGHT "Copyright (C) 2026 RapidAI"
!endif
!ifndef PRODUCT_EXECUTABLE
!define PRODUCT_EXECUTABLE "MaClaw.exe"
!endif
!ifndef CLI_EXECUTABLE
!define CLI_EXECUTABLE "maclaw-cli.exe"
!endif
!ifndef ACP_BRIDGE_EXECUTABLE
!define ACP_BRIDGE_EXECUTABLE "maclaw-acp-bridge.exe"
!endif
!ifndef GEMINI_ACP_EXECUTABLE
!define GEMINI_ACP_EXECUTABLE "gemini-desktop-acp.exe"
!endif
!ifndef PLUGIN_TEST_EXECUTABLE
!define PLUGIN_TEST_EXECUTABLE "plugintest.exe"
!endif
!ifndef RDPD_EXECUTABLE
!define RDPD_EXECUTABLE "maclaw-rdpd.exe"
!endif
!ifndef REQUEST_EXECUTION_LEVEL
    !define REQUEST_EXECUTION_LEVEL "admin"
!endif
!ifndef AUTOSTART_REG_NAME
!define AUTOSTART_REG_NAME "${INFO_PROJECTNAME}"
!endif
; A legacy installer could replace the machine PATH with $INSTDIR when its
; registry read failed. This is the conservative Windows baseline we can
; restore when that exact corruption is detected. Existing custom entries
; cannot be reconstructed once the old installer has overwritten them.
!define DEFAULT_MACHINE_PATH "%SystemRoot%\System32;%SystemRoot%;%SystemRoot%\System32\Wbem;%SystemRoot%\System32\WindowsPowerShell\v1.0\;%SystemRoot%\System32\OpenSSH\"

# Define Wails binaries (passed from command line or hardcoded here for manual build)
!ifndef ARG_WAILS_AMD64_BINARY
!define ARG_WAILS_AMD64_BINARY "..\..\..\dist\MaClaw_amd64.exe"
!endif
!ifndef ARG_WAILS_ARM64_BINARY
!define ARG_WAILS_ARM64_BINARY "..\..\..\dist\MaClaw_arm64.exe"
!endif
!ifndef ARG_MACLAWCLI_AMD64_BINARY
!define ARG_MACLAWCLI_AMD64_BINARY "..\..\..\dist\maclaw-cli_amd64.exe"
!endif
!ifndef ARG_MACLAWCLI_ARM64_BINARY
!define ARG_MACLAWCLI_ARM64_BINARY "..\..\..\dist\maclaw-cli_arm64.exe"
!endif
!ifndef ARG_ACPBRIDGE_AMD64_BINARY
!define ARG_ACPBRIDGE_AMD64_BINARY "..\..\..\dist\maclaw-acp-bridge_amd64.exe"
!endif
!ifndef ARG_ACPBRIDGE_ARM64_BINARY
!define ARG_ACPBRIDGE_ARM64_BINARY "..\..\..\dist\maclaw-acp-bridge_arm64.exe"
!endif
!ifndef ARG_GEMINIACP_AMD64_BINARY
!define ARG_GEMINIACP_AMD64_BINARY "..\..\..\dist\gemini-desktop-acp_amd64.exe"
!endif
!ifndef ARG_GEMINIACP_ARM64_BINARY
!define ARG_GEMINIACP_ARM64_BINARY "..\..\..\dist\gemini-desktop-acp_arm64.exe"
!endif
!ifndef ARG_PLUGINTEST_AMD64_BINARY
!define ARG_PLUGINTEST_AMD64_BINARY "..\..\..\dist\plugintest_amd64.exe"
!endif
!ifndef ARG_PLUGINTEST_ARM64_BINARY
!define ARG_PLUGINTEST_ARM64_BINARY "..\..\..\dist\plugintest_arm64.exe"
!endif
!ifndef ARG_RDPD_AMD64_BINARY
!define ARG_RDPD_AMD64_BINARY "..\..\..\dist\maclaw-rdpd_amd64.exe"
!endif
!ifndef ARG_RDPD_ARM64_BINARY
!define ARG_RDPD_ARM64_BINARY "..\..\..\dist\maclaw-rdpd_arm64.exe"
!endif
!ifndef ARG_PARSEC_VDD_INSTALLER
!define ARG_PARSEC_VDD_INSTALLER "third_party\parsec-vdd-0.45.0.0.exe"
!endif

VIProductVersion "${INFO_PRODUCTVERSION}"
VIFileVersion    "${INFO_PRODUCTVERSION}"
VIAddVersionKey "CompanyName"     "${INFO_COMPANYNAME}"
VIAddVersionKey "FileDescription" "${INFO_PRODUCTNAME} Installer"
VIAddVersionKey "ProductVersion"  "${INFO_PRODUCTVERSION}"
VIAddVersionKey "FileVersion"     "${INFO_PRODUCTVERSION}"
VIAddVersionKey "LegalCopyright"  "${INFO_COPYRIGHT}"
VIAddVersionKey "ProductName"     "${INFO_PRODUCTNAME}"

ManifestDPIAware true

!include "MUI2.nsh"
!include "x64.nsh"
!include "WinMessages.nsh"
; ${GetOptions} reads the /NORUN switch in .onInstSuccess.
!include "FileFunc.nsh"

!ifndef MUI_ICON_PATH
!define MUI_ICON_PATH "..\icon.ico"
!endif
!define MUI_ICON "${MUI_ICON_PATH}"
!define MUI_UNICON "${MUI_ICON_PATH}"
!define MUI_FINISHPAGE_NOAUTOCLOSE
!define MUI_ABORTWARNING

# Launch app checkbox on finish page (checked by default)
# Use ShellExec to avoid launching app with admin privileges
!define MUI_FINISHPAGE_RUN
!define MUI_FINISHPAGE_RUN_TEXT "$(LaunchAfterInstall)"
!define MUI_FINISHPAGE_RUN_FUNCTION LaunchAsCurrentUser

!insertmacro MUI_PAGE_WELCOME
!insertmacro MUI_PAGE_DIRECTORY
!insertmacro MUI_PAGE_INSTFILES
!insertmacro MUI_PAGE_FINISH
!insertmacro MUI_UNPAGE_INSTFILES

# Languages - order matters: first language is the fallback default
!insertmacro MUI_LANGUAGE "English"
!insertmacro MUI_LANGUAGE "SimpChinese"
!insertmacro MUI_LANGUAGE "TradChinese"
!insertmacro MUI_LANGUAGE "Japanese"
!insertmacro MUI_LANGUAGE "Korean"
!insertmacro MUI_LANGUAGE "French"
!insertmacro MUI_LANGUAGE "German"
!insertmacro MUI_LANGUAGE "Spanish"
!insertmacro MUI_LANGUAGE "Russian"
!insertmacro MUI_LANGUAGE "Mongolian"

# Localized strings for finish page
LangString LaunchAfterInstall ${LANG_ENGLISH} "Launch ${INFO_PRODUCTNAME}"
LangString LaunchAfterInstall ${LANG_SIMPCHINESE} "启动 ${INFO_PRODUCTNAME}"
LangString LaunchAfterInstall ${LANG_TRADCHINESE} "啟動 ${INFO_PRODUCTNAME}"
LangString LaunchAfterInstall ${LANG_JAPANESE} "${INFO_PRODUCTNAME} を起動"
LangString LaunchAfterInstall ${LANG_KOREAN} "${INFO_PRODUCTNAME} 실행"
LangString LaunchAfterInstall ${LANG_FRENCH} "Lancer ${INFO_PRODUCTNAME}"
LangString LaunchAfterInstall ${LANG_GERMAN} "${INFO_PRODUCTNAME} starten"
LangString LaunchAfterInstall ${LANG_SPANISH} "Iniciar ${INFO_PRODUCTNAME}"
LangString LaunchAfterInstall ${LANG_RUSSIAN} "Запустить ${INFO_PRODUCTNAME}"
LangString LaunchAfterInstall ${LANG_MONGOLIAN} "${INFO_PRODUCTNAME} эхлүүлэх"

# Localized strings for already-installed dialog
LangString AlreadyInstalled ${LANG_ENGLISH} "${INFO_PRODUCTNAME} is already installed. Do you want to uninstall it first?"
LangString AlreadyInstalled ${LANG_SIMPCHINESE} "${INFO_PRODUCTNAME} 已安装。是否先卸载？"
LangString AlreadyInstalled ${LANG_TRADCHINESE} "${INFO_PRODUCTNAME} 已安裝。是否先解除安裝？"
LangString AlreadyInstalled ${LANG_JAPANESE} "${INFO_PRODUCTNAME} は既にインストールされています。先にアンインストールしますか？"
LangString AlreadyInstalled ${LANG_KOREAN} "${INFO_PRODUCTNAME}이(가) 이미 설치되어 있습니다. 먼저 제거하시겠습니까?"
LangString AlreadyInstalled ${LANG_FRENCH} "${INFO_PRODUCTNAME} est déjà installé. Voulez-vous le désinstaller d'abord ?"
LangString AlreadyInstalled ${LANG_GERMAN} "${INFO_PRODUCTNAME} ist bereits installiert. Möchten Sie es zuerst deinstallieren?"
LangString AlreadyInstalled ${LANG_SPANISH} "${INFO_PRODUCTNAME} ya está instalado. ¿Desea desinstalarlo primero?"
LangString AlreadyInstalled ${LANG_RUSSIAN} "${INFO_PRODUCTNAME} уже установлен. Удалить сначала?"
LangString AlreadyInstalled ${LANG_MONGOLIAN} "${INFO_PRODUCTNAME} аль хэдийн суулгасан байна. Эхлээд устгах уу?"

# Localized strings for running app dialog
LangString AppIsRunning ${LANG_ENGLISH} "${INFO_PRODUCTNAME} is still running. Stop it and continue installing?"
LangString AppIsRunning ${LANG_SIMPCHINESE} "${INFO_PRODUCTNAME} 正在运行。是否停止旧进程并继续安装？"
LangString AppIsRunning ${LANG_TRADCHINESE} "${INFO_PRODUCTNAME} 正在執行。是否停止舊行程並繼續安裝？"
LangString AppIsRunning ${LANG_JAPANESE} "${INFO_PRODUCTNAME} はまだ実行中です。停止してインストールを続行しますか？"
LangString AppIsRunning ${LANG_KOREAN} "${INFO_PRODUCTNAME}이(가) 아직 실행 중입니다. 중지하고 설치를 계속하시겠습니까?"
LangString AppIsRunning ${LANG_FRENCH} "${INFO_PRODUCTNAME} est encore en cours d'exécution. L'arrêter et continuer l'installation ?"
LangString AppIsRunning ${LANG_GERMAN} "${INFO_PRODUCTNAME} wird noch ausgeführt. Beenden und Installation fortsetzen?"
LangString AppIsRunning ${LANG_SPANISH} "${INFO_PRODUCTNAME} aún se está ejecutando. ¿Detenerlo y continuar la instalación?"
LangString AppIsRunning ${LANG_RUSSIAN} "${INFO_PRODUCTNAME} всё ещё запущен. Остановить и продолжить установку?"
LangString AppIsRunning ${LANG_MONGOLIAN} "${INFO_PRODUCTNAME} ажиллаж байна. Зогсоогоод суулгалтыг үргэлжлүүлэх үү?"

LangString AppStillRunning ${LANG_ENGLISH} "${INFO_PRODUCTNAME} could not be stopped. Please close it and run the installer again."
LangString AppStillRunning ${LANG_SIMPCHINESE} "无法停止 ${INFO_PRODUCTNAME}。请手动关闭后重新运行安装程序。"
LangString AppStillRunning ${LANG_TRADCHINESE} "無法停止 ${INFO_PRODUCTNAME}。請手動關閉後重新執行安裝程式。"
LangString AppStillRunning ${LANG_JAPANESE} "${INFO_PRODUCTNAME} を停止できませんでした。手動で閉じてからインストーラーを再実行してください。"
LangString AppStillRunning ${LANG_KOREAN} "${INFO_PRODUCTNAME}을(를) 중지할 수 없습니다. 직접 닫은 후 설치 프로그램을 다시 실행해 주세요."
LangString AppStillRunning ${LANG_FRENCH} "Impossible d'arrêter ${INFO_PRODUCTNAME}. Fermez-le manuellement puis relancez l'installation."
LangString AppStillRunning ${LANG_GERMAN} "${INFO_PRODUCTNAME} konnte nicht beendet werden. Bitte manuell schließen und Installer erneut ausführen."
LangString AppStillRunning ${LANG_SPANISH} "No se pudo detener ${INFO_PRODUCTNAME}. Ciérrelo manualmente y vuelva a ejecutar el instalador."
LangString AppStillRunning ${LANG_RUSSIAN} "Не удалось остановить ${INFO_PRODUCTNAME}. Закройте его вручную и запустите установщик снова."
LangString AppStillRunning ${LANG_MONGOLIAN} "${INFO_PRODUCTNAME}-г зогсоож чадсангүй. Гараар хаагаад суулгагчийг дахин ажиллуулна уу."

# Localized strings for uninstall user data dialog
LangString DeleteUserData ${LANG_ENGLISH} "Do you want to delete user data (.cceasy and part of .maclaw)?$\n$\nThis will remove AI tools and cache.$\nNote: .maclaw/data, .maclaw/models, config.json and memories.json will be preserved."
LangString DeleteUserData ${LANG_SIMPCHINESE} "是否删除用户数据（.cceasy 和部分 .maclaw 内容）？$\n$\n这将删除 AI 工具和缓存。$\n注意：.maclaw/data、.maclaw/models、config.json 和 memories.json 将被保留。"
LangString DeleteUserData ${LANG_TRADCHINESE} "是否刪除使用者資料（.cceasy 和部分 .maclaw 內容）？$\n$\n這將刪除 AI 工具和快取。$\n注意：.maclaw/data、.maclaw/models、config.json 和 memories.json 將被保留。"
LangString DeleteUserData ${LANG_JAPANESE} "ユーザーデータ（.cceasy と .maclaw の一部）を削除しますか？$\n$\nAIツールとキャッシュが削除されます。$\n注意：.maclaw/data、.maclaw/models、config.json、memories.json は保持されます。"
LangString DeleteUserData ${LANG_KOREAN} "사용자 데이터(.cceasy 및 .maclaw 일부)를 삭제하시겠습니까?$\n$\nAI 도구 및 캐시가 삭제됩니다.$\n참고: .maclaw/data, .maclaw/models, config.json 및 memories.json은 보존됩니다."
LangString DeleteUserData ${LANG_FRENCH} "Voulez-vous supprimer les données utilisateur (.cceasy et une partie de .maclaw) ?$\n$\nCela supprimera les outils IA et le cache.$\nNote : .maclaw/data, .maclaw/models, config.json et memories.json seront conservés."
LangString DeleteUserData ${LANG_GERMAN} "Möchten Sie die Benutzerdaten (.cceasy und einen Teil von .maclaw) löschen?$\n$\nDies entfernt KI-Tools und Cache.$\nHinweis: .maclaw/data, .maclaw/models, config.json und memories.json werden beibehalten."
LangString DeleteUserData ${LANG_SPANISH} "¿Desea eliminar los datos de usuario (.cceasy y parte de .maclaw)?$\n$\nEsto eliminará herramientas IA y caché.$\nNota: .maclaw/data, .maclaw/models, config.json y memories.json se conservarán."
LangString DeleteUserData ${LANG_RUSSIAN} "Удалить пользовательские данные (.cceasy и часть .maclaw)?$\n$\nБудут удалены ИИ-инструменты и кэш.$\nПримечание: .maclaw/data, .maclaw/models, config.json и memories.json будут сохранены."
LangString DeleteUserData ${LANG_MONGOLIAN} "Хэрэглэгчийн өгөгдлийг (.cceasy болон .maclaw-ийн зарим хэсгийг) устгах уу?$\n$\nЭнэ нь AI багаж болон кэшийг устгана.$\nАнхаар: .maclaw/data, .maclaw/models, config.json болон memories.json хадгалагдана."

Name "${INFO_PRODUCTNAME}"
OutFile "..\..\..\dist\${INFO_PROJECTNAME}-Setup.exe"
InstallDir "$PROGRAMFILES64\${INFO_COMPANYNAME}\${INFO_PRODUCTNAME}"
ShowInstDetails show
RequestExecutionLevel ${REQUEST_EXECUTION_LEVEL}

# Launch app as current user (not elevated admin)
Function LaunchAsCurrentUser
    ExecShell "" "$INSTDIR\${PRODUCT_EXECUTABLE}"
FunctionEnd

; Restore the machine PATH only when a legacy installer replaced it with this
; app's install directory. Do not append, remove, or otherwise edit a PATH
; with any other value: its entries belong to Windows and the user.
Function RestoreCorruptedMachinePath
    SetRegView 64
    ReadRegStr $0 HKLM "SYSTEM\CurrentControlSet\Control\Session Manager\Environment" "Path"
    StrCmp $0 "" restorePath_done

    Push $0
    Call TrimTrailingBackslash
    Pop $0
    Push $INSTDIR
    Call TrimTrailingBackslash
    Pop $1
    ; Windows path comparison is case-insensitive. This still requires the
    ; entire stored value to be the install directory; a PATH with any extra
    ; entry is deliberately left untouched.
    System::Call 'kernel32::lstrcmpi(t r0, t r1) i .r2'
    StrCmp $2 0 restorePath_match restorePath_done

    restorePath_match:
    DetailPrint "Repairing legacy corrupted machine PATH..."
    WriteRegExpandStr HKLM "SYSTEM\CurrentControlSet\Control\Session Manager\Environment" "Path" "${DEFAULT_MACHINE_PATH}"
    SendMessage ${HWND_BROADCAST} ${WM_SETTINGCHANGE} 0 "STR:Environment" /TIMEOUT=5000
    restorePath_done:
FunctionEnd

; Trim one trailing backslash from the string passed on the stack.
Function TrimTrailingBackslash
    Exch $2
    Push $3
    StrLen $3 $2
    IntCmp $3 0 trimTrailingBackslash_done trimTrailingBackslash_done
    IntOp $3 $3 - 1
    StrCpy $3 $2 1 $3
    StrCmp $3 "\" 0 trimTrailingBackslash_done
        StrLen $3 $2
        IntOp $3 $3 - 1
        StrCpy $2 $2 $3
    trimTrailingBackslash_done:
    Pop $3
    Exch $2
FunctionEnd

; Resolve the install directory of an existing installation before anything can
; Abort. $INSTDIR still holds the default path that early, so a custom install
; directory would make the silent-abort relaunch look in the wrong folder.
; Read-only: it only copies InstallLocation over $INSTDIR when present.
Function ResolveExistingInstallDir
    ; New installers write to the 64-bit view; the 32-bit fallback finds builds
    ; made before that handling was made explicit. Without it an upgrade from an
    ; old 32-bit-view install would relaunch the default path.
    SetRegView 64
    ReadRegStr $R2 HKLM "Software\Microsoft\Windows\CurrentVersion\Uninstall\${INFO_PRODUCTNAME}" "InstallLocation"
    StrCmp $R2 "" 0 resolveExistingInstallDirApply
    SetRegView 32
    ReadRegStr $R2 HKLM "Software\Microsoft\Windows\CurrentVersion\Uninstall\${INFO_PRODUCTNAME}" "InstallLocation"
    StrCmp $R2 "" resolveExistingInstallDirDone
    resolveExistingInstallDirApply:
        StrCpy $INSTDIR $R2
    resolveExistingInstallDirDone:
    ; Restore the view the rest of .onInit expects to start from.
    SetRegView 64
FunctionEnd

; Relaunch the installed app through explorer: it runs as the logged-on user, so
; the app does not inherit the installer's elevation. Used both after a
; successful silent install and after a silent run that had to Abort — the
; in-app updater quit before launching us, so leaving nothing running after a
; silent abort looks like a crash.
Function SilentRelaunchApp
    IfFileExists "$INSTDIR\${PRODUCT_EXECUTABLE}" 0 silentRelaunchDone
    Exec '"$WINDIR\explorer.exe" "$INSTDIR\${PRODUCT_EXECUTABLE}"'
    silentRelaunchDone:
FunctionEnd

; Stop a console process without flashing a console window. taskkill is a
; console program, and ExecWait on it would paint a black window over a silent
; install. nsExec::Exec runs it hidden and leaves the exit code on the stack.
Function SilentTaskKill
    Exch $0
    nsExec::Exec 'taskkill /F /IM "$0"'
    Pop $1
    Pop $0
FunctionEnd

Function .onInstSuccess
    IfSilent onInstSuccessRunCheck onInstSuccessDone
    onInstSuccessRunCheck:
    # Fleet deployment (SCCM/Intune/scripts) can pass /NORUN to install
    # silently without starting the app on every machine. The in-app updater
    # does not pass it: it quit the app before launching the installer, so a
    # silent update that ends with nothing running looks like a crash.
    ${GetOptions} $CMDLINE "/NORUN" $R0
    IfErrors onInstSuccessRelaunch onInstSuccessDone
    onInstSuccessRelaunch:
    # A failure here only costs the auto-relaunch — the update itself is
    # already installed.
    Call SilentRelaunchApp
    onInstSuccessDone:
FunctionEnd

; An aborted silent run would otherwise leave the user with no window at all
; (the in-app updater already quit) and no message explaining it, which reads as
; a crash. Bring the still-installed build back instead.
Function .onInstFailed
    IfSilent onInstFailedRelaunch onInstFailedDone
    onInstFailedRelaunch:
    Call SilentRelaunchApp
    onInstFailedDone:
FunctionEnd

; Abort the current silent run after putting the installed build back, so a
; silent failure never ends with nothing running. Interactive runs keep the
; normal Abort behaviour (the wizard just closes).
Function AbortSilentOrExit
    IfSilent abortSilentOrExitRelaunch abortSilentOrExitDone
    abortSilentOrExitRelaunch:
    Call SilentRelaunchApp
    abortSilentOrExitDone:
    Abort
FunctionEnd

Function .onInit
    # Auto-detect system language (no dialog)
    System::Call 'kernel32::GetUserDefaultUILanguage() i .r0'
    # Chinese Simplified: 0x0804, Traditional: 0x0404, Japanese: 0x0411, Korean: 0x0412
    # French: 0x040C, German: 0x0407, Spanish: 0x0C0A, Russian: 0x0419
    # Cyrillic Mongolian (Mongolia): 0x0450 = 1104. Traditional Mongolian 0x0850 = 2128 stays English.
    StrCmp $0 "2052" lang_zh_cn
    StrCmp $0 "1028" lang_zh_tw
    StrCmp $0 "1041" lang_ja
    StrCmp $0 "1042" lang_ko
    StrCmp $0 "1036" lang_fr
    StrCmp $0 "1031" lang_de
    StrCmp $0 "3082" lang_es
    StrCmp $0 "1049" lang_ru
    StrCmp $0 "1104" lang_mn
    Goto lang_en

    lang_zh_cn:
        StrCpy $LANGUAGE ${LANG_SIMPCHINESE}
        Goto lang_done
    lang_zh_tw:
        StrCpy $LANGUAGE ${LANG_TRADCHINESE}
        Goto lang_done
    lang_ja:
        StrCpy $LANGUAGE ${LANG_JAPANESE}
        Goto lang_done
    lang_ko:
        StrCpy $LANGUAGE ${LANG_KOREAN}
        Goto lang_done
    lang_fr:
        StrCpy $LANGUAGE ${LANG_FRENCH}
        Goto lang_done
    lang_de:
        StrCpy $LANGUAGE ${LANG_GERMAN}
        Goto lang_done
    lang_es:
        StrCpy $LANGUAGE ${LANG_SPANISH}
        Goto lang_done
    lang_ru:
        StrCpy $LANGUAGE ${LANG_RUSSIAN}
        Goto lang_done
    lang_mn:
        StrCpy $LANGUAGE ${LANG_MONGOLIAN}
        Goto lang_done
    lang_en:
        StrCpy $LANGUAGE ${LANG_ENGLISH}
    lang_done:

    # Resolve an existing installation's directory before any Abort path can
    # reach SilentRelaunchApp; $INSTDIR is still the default until here.
    Call ResolveExistingInstallDir

    # Stop old running GUI only after user confirms; otherwise exit.
    nsExec::ExecToStack 'cmd /c tasklist /FI "IMAGENAME eq ${PRODUCT_EXECUTABLE}" /NH | find /I "${PRODUCT_EXECUTABLE}" >nul'
    Pop $R1
    StrCmp $R1 "0" appRunning appNotRunning

    appRunning:
    # /SD answers "yes" when the installer runs silently (in-app online
    # update): the updater has already quit the app, and any old process still
    # around must be stopped or the upgrade cannot replace its files.
    MessageBox MB_YESNO|MB_ICONEXCLAMATION "$(AppIsRunning)" /SD IDYES IDYES stopApp
    Call AbortSilentOrExit

    stopApp:
    # nsExec keeps taskkill's console window hidden; ExecWait would flash a
    # black window in the middle of a silent install.
    Push "${PRODUCT_EXECUTABLE}"
    Call SilentTaskKill
    Sleep 1000
    nsExec::ExecToStack 'cmd /c tasklist /FI "IMAGENAME eq ${PRODUCT_EXECUTABLE}" /NH | find /I "${PRODUCT_EXECUTABLE}" >nul'
    Pop $R1
    StrCmp $R1 "0" appStillRunning appNotRunning

    appStillRunning:
    MessageBox MB_OK|MB_ICONSTOP "$(AppStillRunning)" /SD IDOK
    Call AbortSilentOrExit

    appNotRunning:
    # Stop helper CLI if a long-running watch/poll is active before upgrade.
    Push "${CLI_EXECUTABLE}"
    Call SilentTaskKill
    # VS Code owns the ACP bridge process, so it can still be running when
    # MaClaw itself is closed. Stop it before replacing the bundled binary.
    Push "${ACP_BRIDGE_EXECUTABLE}"
    Call SilentTaskKill
    # The Gemini desktop bridge can also outlive MaClaw (ACP/MCP clients spawn
    # it as a stdio helper). Stop it before replacing the bundled binary.
    Push "${GEMINI_ACP_EXECUTABLE}"
    Call SilentTaskKill
    # Stop existing MaClawRDPD NT service and process before replacing binary.
    IfFileExists "$INSTDIR\${RDPD_EXECUTABLE}" 0 +2
        nsExec::Exec '"$INSTDIR\${RDPD_EXECUTABLE}" --service-stop'
    Pop $0
    Push "${RDPD_EXECUTABLE}"
    Call SilentTaskKill

    # New installers write their registry entries to the 64-bit view. Check it
    # first, but retain a 32-bit fallback so upgrades can find installers built
    # before registry-view handling was made explicit.
    SetRegView 64
    ReadRegStr $R0 HKLM "Software\Microsoft\Windows\CurrentVersion\Uninstall\${INFO_PRODUCTNAME}" "UninstallString"
    StrCmp $R0 "" 0 installed
    SetRegView 32
    ReadRegStr $R0 HKLM "Software\Microsoft\Windows\CurrentVersion\Uninstall\${INFO_PRODUCTNAME}" "UninstallString"
    StrCmp $R0 "" notInstalled

    installed:
    # Preserve user's original install directory if they chose a custom path.
    # Re-read here rather than relying on ResolveExistingInstallDir: the
    # UninstallString lookup above may have fallen back to the 32-bit view, and
    # InstallLocation has to be read from the same view that found the entry.
    ReadRegStr $R1 HKLM "Software\Microsoft\Windows\CurrentVersion\Uninstall\${INFO_PRODUCTNAME}" "InstallLocation"
    StrCmp $R1 "" +2
        StrCpy $INSTDIR $R1
    # Only repair a legacy PATH after confirming this product is installed and
    # resolving its actual install directory. This avoids changing a PATH that
    # merely happens to equal the default directory on a clean machine.
    Call RestoreCorruptedMachinePath
    # A silent run is the in-app online update: install over the existing build
    # in place instead of uninstalling first. Uninstalling would empty $INSTDIR,
    # so a failure part-way through the new install would leave the user with no
    # application at all; the install section replaces every file it ships, and
    # the WebView2 profile lives outside $INSTDIR, so nothing needs removing.
    IfSilent notInstalled
    MessageBox MB_YESNO|MB_ICONEXCLAMATION "$(AlreadyInstalled)" /SD IDYES IDYES uninstall
    Abort
    
    uninstall:
    # $R0 already carries the quotes written by the install section. Wrapping it
    # in another pair produced ""path"" — an empty executable name — so the
    # uninstaller never actually ran. Strip them, then quote exactly once.
    StrCpy $R1 $R0 1
    StrCmp $R1 '$\"' 0 uninstallExec
        StrCpy $R1 $R0 '' 1
        StrCpy $R0 $R1 -1
    uninstallExec:
    ExecWait '"$R0" /S _?=$INSTDIR'
    Delete "$INSTDIR\uninstall.exe"
    RMDir "$INSTDIR"
    
    notInstalled:
FunctionEnd

Section
    SetShellVarContext all
    # Keep all machine-level app registry entries in the same (native) view.
    SetRegView 64
    SetOutPath $INSTDIR

    # Architecture detection and file installation
    ${If} ${IsNativeARM64}
        DetailPrint "Detected ARM64 Architecture"
        ; The ARM64 MaClaw binary is embedded at compile time. A build on an x86
        ; host cannot produce it (no aarch64 CGO toolchain), so the installer
        ; params then define BUILD_SKIP_ARM64_GUI: the ARM64 install stops with
        ; a clear message instead of shipping a broken install.
!ifdef BUILD_SKIP_ARM64_GUI
        MessageBox MB_OK|MB_ICONSTOP "This installer was built without the ARM64 MaClaw binary." /SD IDOK
        Abort
!else
        File "/oname=${PRODUCT_EXECUTABLE}" "${ARG_WAILS_ARM64_BINARY}"
!endif
        File "/oname=${CLI_EXECUTABLE}" "${ARG_MACLAWCLI_ARM64_BINARY}"
        # Required by the bundled MaClaw VS Code ACP integration.  Do not let
        # NSIS quietly produce a broken installer when this build artifact is absent.
        File "/oname=${ACP_BRIDGE_EXECUTABLE}" "${ARG_ACPBRIDGE_ARM64_BINARY}"
        # Bundled Gemini for Windows desktop ACP/MCP bridge. Required for the
        # same reason as the VS Code bridge: never ship an installer missing it.
        File "/oname=${GEMINI_ACP_EXECUTABLE}" "${ARG_GEMINIACP_ARM64_BINARY}"
        # plugintest: optional (CI does not yet build dist\plugintest_arm64.exe and
        # passes no -DARG_PLUGINTEST_ARM64_BINARY); /nonfatal so a missing source is
        # skipped rather than aborting makensis, matching the UIA sidecar below.
        File /nonfatal "/oname=${PLUGIN_TEST_EXECUTABLE}" "${ARG_PLUGINTEST_ARM64_BINARY}"
        # MaClaw Remote Desktop Service (MRDP/2): optional if omitted in CI.
        File /nonfatal "/oname=${RDPD_EXECUTABLE}" "${ARG_RDPD_ARM64_BINARY}"
    ${ElseIf} ${IsNativeAMD64}
        DetailPrint "Detected AMD64 Architecture"
        File "/oname=${PRODUCT_EXECUTABLE}" "${ARG_WAILS_AMD64_BINARY}"
        File "/oname=${CLI_EXECUTABLE}" "${ARG_MACLAWCLI_AMD64_BINARY}"
        # Required by the bundled MaClaw VS Code ACP integration.  Do not let
        # NSIS quietly produce a broken installer when this build artifact is absent.
        File "/oname=${ACP_BRIDGE_EXECUTABLE}" "${ARG_ACPBRIDGE_AMD64_BINARY}"
        # Bundled Gemini for Windows desktop ACP/MCP bridge (see ARM64 branch).
        File "/oname=${GEMINI_ACP_EXECUTABLE}" "${ARG_GEMINIACP_AMD64_BINARY}"
        # plugintest: optional (see ARM64 branch); /nonfatal so a missing source is
        # skipped rather than aborting makensis.
        File /nonfatal "/oname=${PLUGIN_TEST_EXECUTABLE}" "${ARG_PLUGINTEST_AMD64_BINARY}"
        # MaClaw Remote Desktop Service (MRDP/2): optional if omitted in CI.
        File /nonfatal "/oname=${RDPD_EXECUTABLE}" "${ARG_RDPD_AMD64_BINARY}"
    ${Else}
        MessageBox MB_OK|MB_ICONSTOP "Unsupported architecture." /SD IDOK
        Abort
    ${EndIf}

    # Computer Use: prebuilt Windows UIA sidecar (AnyCPU). Optional if build skipped.
    DetailPrint "Installing Computer Use UIA sidecar (if present in dist)..."
    File /nonfatal "/oname=maclaw-uia-sidecar.exe" "..\..\..\dist\maclaw-uia-sidecar.exe"

    # Install and start bundled MaClaw Remote Desktop Service (MaClawRDPD).
    IfFileExists "$INSTDIR\${RDPD_EXECUTABLE}" 0 skipRDPDInstall
        DetailPrint "Configuring MaClaw Remote Desktop Service (MaClawRDPD)..."
        ReadRegStr $R3 HKLM "SYSTEM\CurrentControlSet\Control\Session Manager\Environment" "MACLAW_MRDP_TOKEN"
        StrCmp $R3 "" 0 rdpdTokenReady
            DetailPrint "Generating MACLAW_MRDP_TOKEN for MaClawRDPD..."
            nsExec::ExecToLog "powershell.exe -NoProfile -ExecutionPolicy Bypass -Command $\"$$b=New-Object byte[] 32; [System.Security.Cryptography.RandomNumberGenerator]::Create().GetBytes($$b); $$t=([BitConverter]::ToString($$b) -replace '-','').ToLower(); [Environment]::SetEnvironmentVariable('MACLAW_MRDP_TOKEN',$$t,'Machine')$\""
            SendMessage ${HWND_BROADCAST} ${WM_SETTINGCHANGE} 0 "STR:Environment" /TIMEOUT=5000
        rdpdTokenReady:
        DeleteRegValue HKCU "Software\Microsoft\Windows\CurrentVersion\Run" "MaClawRDPD"
        nsExec::Exec 'sc.exe stop MaClawRDPD'
        Pop $0
        nsExec::Exec 'taskkill /IM ${RDPD_EXECUTABLE} /F'
        Pop $0
        Sleep 1000
        nsExec::Exec 'sc.exe delete MaClawRDPD'
        Pop $0
        Sleep 1000
        nsExec::ExecToLog '"$INSTDIR\${RDPD_EXECUTABLE}" --service-install --listen 0.0.0.0:19100'
        nsExec::Exec 'netsh advfirewall firewall delete rule name="MaClawRDPD LAN 19100"'
        Pop $0
        nsExec::Exec 'netsh advfirewall firewall add rule name="MaClawRDPD LAN 19100" dir=in action=allow protocol=TCP localport=19100 profile=any remoteip=localsubnet'
        Pop $0
        nsExec::ExecToLog '"$INSTDIR\${RDPD_EXECUTABLE}" --service-start'
    skipRDPDInstall:

    # Install bundled Parsec Virtual Display Driver (ParsecVDD) if not already present.
    # Provides high-resolution 16:9 displays (up to 4K) on headless machines / console sessions.
    SetOutPath "$TEMP"
    File /nonfatal "/oname=parsec-vdd-setup.exe" "${ARG_PARSEC_VDD_INSTALLER}"
    SetOutPath "$INSTDIR"
    IfFileExists "$TEMP\parsec-vdd-setup.exe" 0 skipParsecVDDInstall
        nsExec::Exec 'cmd.exe /C reg.exe query "HKLM\SYSTEM\CurrentControlSet\Enum\ROOT\DISPLAY" /s 2>nul | findstr /I "Root\Parsec\VDA" >nul'
        Pop $0
        IntCmp $0 0 parsecVDDAlreadyInstalled
            DetailPrint "Installing Parsec Virtual Display Driver (ParsecVDD)..."
            nsExec::ExecToLog '"$TEMP\parsec-vdd-setup.exe" /S'
            Pop $0
            DetailPrint "ParsecVDD installer exited with code $0"
            IntCmp $0 0 0 parsecVDDDone parsecVDDDone
            SetRegView 64
            WriteRegStr HKLM "Software\Microsoft\Windows\CurrentVersion\Uninstall\${INFO_PRODUCTNAME}" "ParsecVDDInstalledByMaClaw" "1"
            Goto parsecVDDDone
        parsecVDDAlreadyInstalled:
            DetailPrint "Parsec Virtual Display Driver (ParsecVDD) already installed."
        parsecVDDDone:
        Delete "$TEMP\parsec-vdd-setup.exe"
    skipParsecVDDInstall:

    # Install other assets if any (e.g., from wails.json assets or specific files)
    # File "..\..\frontend\dist\..." # Frontend is embedded in binary

    # Enable Windows Long Path Support (required for npm cache and AI tools)
    DetailPrint "Enabling Windows Long Path Support..."
    WriteRegDWORD HKLM "SYSTEM\CurrentControlSet\Control\FileSystem" "LongPathsEnabled" 1

    # Create Shortcuts
    Delete "$SMPROGRAMS\${INFO_PRODUCTNAME}.lnk"
    CreateShortcut "$SMPROGRAMS\${INFO_PRODUCTNAME}.lnk" "$INSTDIR\${PRODUCT_EXECUTABLE}"
    
    Delete "$DESKTOP\${INFO_PRODUCTNAME}.lnk"
    CreateShortCut "$DESKTOP\${INFO_PRODUCTNAME}.lnk" "$INSTDIR\${PRODUCT_EXECUTABLE}"

    # Browser pages use maclaw:// to open the installed desktop app
    # (invitation onboarding and cloud-workspace share import). Keep the
    # scheme fixed across OEM brands: it is part of the public URL contract.
    WriteRegStr HKLM "Software\Classes\maclaw" "" "MaClaw invitation onboarding link"
    WriteRegStr HKLM "Software\Classes\maclaw" "URL Protocol" ""
    WriteRegStr HKLM "Software\Classes\maclaw\DefaultIcon" "" "$INSTDIR\${PRODUCT_EXECUTABLE},0"
    WriteRegStr HKLM "Software\Classes\maclaw\shell\open\command" "" "$\"$INSTDIR\${PRODUCT_EXECUTABLE}$\" $\"%1$\""

    # Extra per-brand verb. It does not replace shell\open, so a double-click
    # still uses the user's default handler. MultiSelectModel=Document starts
    # one process per selected file; the companion lock gathers the tabs.
    #
    # Windows 11's compact menu hides static verbs registered only on
    # Classes\*\shell (they stay under "Show more options"). The same verb
    # name is also written on SystemFileAssociations for the types the
    # companion opens, which is the registration the compact menu shows.
    # Explorer merges identical verb names, so a file does not get two items.
    # NeverDefault keeps this from becoming the double-click command.
    !macro FileCompanionAddVerb ROOT
        WriteRegStr HKLM "${ROOT}" "" "用 ${INFO_PRODUCTNAME} 伴读打开"
        WriteRegStr HKLM "${ROOT}" "MUIVerb" "用 ${INFO_PRODUCTNAME} 伴读打开"
        WriteRegStr HKLM "${ROOT}" "MultiSelectModel" "Document"
        WriteRegStr HKLM "${ROOT}" "NeverDefault" ""
        WriteRegStr HKLM "${ROOT}" "Icon" "$INSTDIR\${PRODUCT_EXECUTABLE},0"
        WriteRegStr HKLM "${ROOT}\command" "" "$\"$INSTDIR\${PRODUCT_EXECUTABLE}$\" open-file $\"%1$\""
    !macroend
    !macro FileCompanionRemoveVerb ROOT
        DeleteRegKey HKLM "${ROOT}"
    !macroend
    # Install and uninstall both expand this list. A type added on only one
    # side would survive uninstall or never appear after install.
    !macro FileCompanionVerbTargets OP
        !insertmacro ${OP} "Software\Classes\*\shell\${INFO_PROJECTNAME}.FileCompanion"
        !insertmacro ${OP} "Software\Classes\SystemFileAssociations\text\shell\${INFO_PROJECTNAME}.FileCompanion"
        !insertmacro ${OP} "Software\Classes\SystemFileAssociations\image\shell\${INFO_PROJECTNAME}.FileCompanion"
        !insertmacro ${OP} "Software\Classes\SystemFileAssociations\document\shell\${INFO_PROJECTNAME}.FileCompanion"
        !insertmacro ${OP} "Software\Classes\SystemFileAssociations\video\shell\${INFO_PROJECTNAME}.FileCompanion"
        !insertmacro ${OP} "Software\Classes\SystemFileAssociations\audio\shell\${INFO_PROJECTNAME}.FileCompanion"
        !insertmacro ${OP} "Software\Classes\SystemFileAssociations\.pdf\shell\${INFO_PROJECTNAME}.FileCompanion"
        !insertmacro ${OP} "Software\Classes\SystemFileAssociations\.docx\shell\${INFO_PROJECTNAME}.FileCompanion"
        !insertmacro ${OP} "Software\Classes\SystemFileAssociations\.doc\shell\${INFO_PROJECTNAME}.FileCompanion"
        !insertmacro ${OP} "Software\Classes\SystemFileAssociations\.docm\shell\${INFO_PROJECTNAME}.FileCompanion"
        !insertmacro ${OP} "Software\Classes\SystemFileAssociations\.dot\shell\${INFO_PROJECTNAME}.FileCompanion"
        !insertmacro ${OP} "Software\Classes\SystemFileAssociations\.dotx\shell\${INFO_PROJECTNAME}.FileCompanion"
        !insertmacro ${OP} "Software\Classes\SystemFileAssociations\.wps\shell\${INFO_PROJECTNAME}.FileCompanion"
        !insertmacro ${OP} "Software\Classes\SystemFileAssociations\.wpt\shell\${INFO_PROJECTNAME}.FileCompanion"
        !insertmacro ${OP} "Software\Classes\SystemFileAssociations\.rtf\shell\${INFO_PROJECTNAME}.FileCompanion"
        !insertmacro ${OP} "Software\Classes\SystemFileAssociations\.odt\shell\${INFO_PROJECTNAME}.FileCompanion"
        !insertmacro ${OP} "Software\Classes\SystemFileAssociations\.xls\shell\${INFO_PROJECTNAME}.FileCompanion"
        !insertmacro ${OP} "Software\Classes\SystemFileAssociations\.xlsx\shell\${INFO_PROJECTNAME}.FileCompanion"
        !insertmacro ${OP} "Software\Classes\SystemFileAssociations\.xlsm\shell\${INFO_PROJECTNAME}.FileCompanion"
        !insertmacro ${OP} "Software\Classes\SystemFileAssociations\.xlsb\shell\${INFO_PROJECTNAME}.FileCompanion"
        !insertmacro ${OP} "Software\Classes\SystemFileAssociations\.et\shell\${INFO_PROJECTNAME}.FileCompanion"
        !insertmacro ${OP} "Software\Classes\SystemFileAssociations\.ett\shell\${INFO_PROJECTNAME}.FileCompanion"
        !insertmacro ${OP} "Software\Classes\SystemFileAssociations\.ods\shell\${INFO_PROJECTNAME}.FileCompanion"
        !insertmacro ${OP} "Software\Classes\SystemFileAssociations\.ppt\shell\${INFO_PROJECTNAME}.FileCompanion"
        !insertmacro ${OP} "Software\Classes\SystemFileAssociations\.pptx\shell\${INFO_PROJECTNAME}.FileCompanion"
        !insertmacro ${OP} "Software\Classes\SystemFileAssociations\.pptm\shell\${INFO_PROJECTNAME}.FileCompanion"
        !insertmacro ${OP} "Software\Classes\SystemFileAssociations\.pps\shell\${INFO_PROJECTNAME}.FileCompanion"
        !insertmacro ${OP} "Software\Classes\SystemFileAssociations\.ppsx\shell\${INFO_PROJECTNAME}.FileCompanion"
        !insertmacro ${OP} "Software\Classes\SystemFileAssociations\.dps\shell\${INFO_PROJECTNAME}.FileCompanion"
        !insertmacro ${OP} "Software\Classes\SystemFileAssociations\.dpt\shell\${INFO_PROJECTNAME}.FileCompanion"
        !insertmacro ${OP} "Software\Classes\SystemFileAssociations\.odp\shell\${INFO_PROJECTNAME}.FileCompanion"
        !insertmacro ${OP} "Software\Classes\SystemFileAssociations\.md\shell\${INFO_PROJECTNAME}.FileCompanion"
        !insertmacro ${OP} "Software\Classes\SystemFileAssociations\.markdown\shell\${INFO_PROJECTNAME}.FileCompanion"
        !insertmacro ${OP} "Software\Classes\SystemFileAssociations\.txt\shell\${INFO_PROJECTNAME}.FileCompanion"
        !insertmacro ${OP} "Software\Classes\SystemFileAssociations\.text\shell\${INFO_PROJECTNAME}.FileCompanion"
        !insertmacro ${OP} "Software\Classes\SystemFileAssociations\.log\shell\${INFO_PROJECTNAME}.FileCompanion"
        !insertmacro ${OP} "Software\Classes\SystemFileAssociations\.html\shell\${INFO_PROJECTNAME}.FileCompanion"
        !insertmacro ${OP} "Software\Classes\SystemFileAssociations\.htm\shell\${INFO_PROJECTNAME}.FileCompanion"
        !insertmacro ${OP} "Software\Classes\SystemFileAssociations\.tex\shell\${INFO_PROJECTNAME}.FileCompanion"
        !insertmacro ${OP} "Software\Classes\SystemFileAssociations\.latex\shell\${INFO_PROJECTNAME}.FileCompanion"
        !insertmacro ${OP} "Software\Classes\SystemFileAssociations\.ltx\shell\${INFO_PROJECTNAME}.FileCompanion"
        !insertmacro ${OP} "Software\Classes\SystemFileAssociations\.png\shell\${INFO_PROJECTNAME}.FileCompanion"
        !insertmacro ${OP} "Software\Classes\SystemFileAssociations\.jpg\shell\${INFO_PROJECTNAME}.FileCompanion"
        !insertmacro ${OP} "Software\Classes\SystemFileAssociations\.jpeg\shell\${INFO_PROJECTNAME}.FileCompanion"
        !insertmacro ${OP} "Software\Classes\SystemFileAssociations\.gif\shell\${INFO_PROJECTNAME}.FileCompanion"
        !insertmacro ${OP} "Software\Classes\SystemFileAssociations\.webp\shell\${INFO_PROJECTNAME}.FileCompanion"
        !insertmacro ${OP} "Software\Classes\SystemFileAssociations\.bmp\shell\${INFO_PROJECTNAME}.FileCompanion"
        !insertmacro ${OP} "Software\Classes\SystemFileAssociations\.svg\shell\${INFO_PROJECTNAME}.FileCompanion"
        !insertmacro ${OP} "Software\Classes\SystemFileAssociations\.ico\shell\${INFO_PROJECTNAME}.FileCompanion"
        !insertmacro ${OP} "Software\Classes\SystemFileAssociations\.tif\shell\${INFO_PROJECTNAME}.FileCompanion"
        !insertmacro ${OP} "Software\Classes\SystemFileAssociations\.tiff\shell\${INFO_PROJECTNAME}.FileCompanion"
        !insertmacro ${OP} "Software\Classes\SystemFileAssociations\.heic\shell\${INFO_PROJECTNAME}.FileCompanion"
        !insertmacro ${OP} "Software\Classes\SystemFileAssociations\.mp4\shell\${INFO_PROJECTNAME}.FileCompanion"
        !insertmacro ${OP} "Software\Classes\SystemFileAssociations\.webm\shell\${INFO_PROJECTNAME}.FileCompanion"
        !insertmacro ${OP} "Software\Classes\SystemFileAssociations\.mov\shell\${INFO_PROJECTNAME}.FileCompanion"
        !insertmacro ${OP} "Software\Classes\SystemFileAssociations\.avi\shell\${INFO_PROJECTNAME}.FileCompanion"
        !insertmacro ${OP} "Software\Classes\SystemFileAssociations\.mkv\shell\${INFO_PROJECTNAME}.FileCompanion"
        !insertmacro ${OP} "Software\Classes\SystemFileAssociations\.m4v\shell\${INFO_PROJECTNAME}.FileCompanion"
        !insertmacro ${OP} "Software\Classes\SystemFileAssociations\.mp3\shell\${INFO_PROJECTNAME}.FileCompanion"
        !insertmacro ${OP} "Software\Classes\SystemFileAssociations\.wav\shell\${INFO_PROJECTNAME}.FileCompanion"
        !insertmacro ${OP} "Software\Classes\SystemFileAssociations\.ogg\shell\${INFO_PROJECTNAME}.FileCompanion"
        !insertmacro ${OP} "Software\Classes\SystemFileAssociations\.m4a\shell\${INFO_PROJECTNAME}.FileCompanion"
        !insertmacro ${OP} "Software\Classes\SystemFileAssociations\.aac\shell\${INFO_PROJECTNAME}.FileCompanion"
        !insertmacro ${OP} "Software\Classes\SystemFileAssociations\.flac\shell\${INFO_PROJECTNAME}.FileCompanion"
        !insertmacro ${OP} "Software\Classes\SystemFileAssociations\.oga\shell\${INFO_PROJECTNAME}.FileCompanion"
    !macroend
    !insertmacro FileCompanionVerbTargets FileCompanionAddVerb
    Call CompanionInstallBrowserPlugins
    System::Call 'shell32::SHChangeNotify(i 0x08000000, i 0, i 0, i 0)'

    
    # Taskbar pinning is restricted by Windows. 
    # We can't programmatically pin to taskbar reliably on Win10/11 without using non-standard methods.
    
    # Write Uninstaller
    WriteUninstaller "$INSTDIR\uninstall.exe"
    
    # Registry keys for Add/Remove programs
    WriteRegStr HKLM "Software\Microsoft\Windows\CurrentVersion\Uninstall\${INFO_PRODUCTNAME}" "DisplayName" "${INFO_PRODUCTNAME}"
    WriteRegStr HKLM "Software\Microsoft\Windows\CurrentVersion\Uninstall\${INFO_PRODUCTNAME}" "UninstallString" "$\"$INSTDIR\uninstall.exe$\""
    WriteRegStr HKLM "Software\Microsoft\Windows\CurrentVersion\Uninstall\${INFO_PRODUCTNAME}" "QuietUninstallString" "$\"$INSTDIR\uninstall.exe$\" /S"
    WriteRegStr HKLM "Software\Microsoft\Windows\CurrentVersion\Uninstall\${INFO_PRODUCTNAME}" "InstallLocation" "$INSTDIR"
    WriteRegStr HKLM "Software\Microsoft\Windows\CurrentVersion\Uninstall\${INFO_PRODUCTNAME}" "DisplayIcon" "$INSTDIR\${PRODUCT_EXECUTABLE}"
    WriteRegStr HKLM "Software\Microsoft\Windows\CurrentVersion\Uninstall\${INFO_PRODUCTNAME}" "Publisher" "${INFO_COMPANYNAME}"
    WriteRegStr HKLM "Software\Microsoft\Windows\CurrentVersion\Uninstall\${INFO_PRODUCTNAME}" "DisplayVersion" "${INFO_PRODUCTVERSION}"

    # Start automatically after Windows sign-in
    WriteRegStr HKLM "Software\Microsoft\Windows\CurrentVersion\Run" "${AUTOSTART_REG_NAME}" "$\"$INSTDIR\${PRODUCT_EXECUTABLE}$\" autostart"
SectionEnd

; $0 in and out. A registry path counts only when that file is still on disk,
; so an uninstalled browser's leftover App Paths key is not a hit. Quotes
; around the path are stripped. An empty result means not installed.
Function CompanionExistingExe
    Push $4
    ${StrRep} $4 $0 "$\"" ""
    StrCpy $0 $4
    StrCmp $0 "" companion_exe_miss
    IfFileExists "$0" companion_exe_hit companion_exe_miss
    companion_exe_hit:
    Pop $4
    Return
    companion_exe_miss:
    StrCpy $0 ""
    Pop $4
FunctionEnd

; CompanionFindBrowser leaves the executable path in $0, or empty when that
; browser is not installed. $1 is the exe name (chrome.exe / msedge.exe).
; $2 is the directory under Program Files and LocalAppData
; (Google\Chrome\Application or Microsoft\Edge\Application).
; $LOCALAPPDATA is the account running this elevated installer. A per-user
; browser that belongs to a different standard user is found only when App
; Paths or Program Files still points at it.
Function CompanionFindBrowser
    Push $4
    StrCpy $0 ""
    SetRegView 64
    ReadRegStr $0 HKLM "Software\Microsoft\Windows\CurrentVersion\App Paths\$1" ""
    Call CompanionExistingExe
    StrCmp $0 "" 0 companion_find_hit
    ReadRegStr $0 HKCU "Software\Microsoft\Windows\CurrentVersion\App Paths\$1" ""
    Call CompanionExistingExe
    StrCmp $0 "" 0 companion_find_hit
    SetRegView 32
    ReadRegStr $0 HKLM "Software\Microsoft\Windows\CurrentVersion\App Paths\$1" ""
    Call CompanionExistingExe
    StrCmp $0 "" 0 companion_find_hit
    ReadRegStr $0 HKCU "Software\Microsoft\Windows\CurrentVersion\App Paths\$1" ""
    Call CompanionExistingExe
    StrCmp $0 "" 0 companion_find_hit
    IfFileExists "$PROGRAMFILES64\$2\$1" 0 companion_find_pf32
    StrCpy $0 "$PROGRAMFILES64\$2\$1"
    Goto companion_find_hit
    companion_find_pf32:
    IfFileExists "$PROGRAMFILES32\$2\$1" 0 companion_find_local
    StrCpy $0 "$PROGRAMFILES32\$2\$1"
    Goto companion_find_hit
    companion_find_local:
    IfFileExists "$LOCALAPPDATA\$2\$1" 0 companion_find_miss
    StrCpy $0 "$LOCALAPPDATA\$2\$1"
    Goto companion_find_hit
    companion_find_miss:
    StrCpy $0 ""
    companion_find_hit:
    SetRegView 64
    Pop $4
FunctionEnd

; $0 out: "1" when com.maclaw.companion.json is UTF-8 on disk, empty on failure.
; Unicode NSIS FileWrite writes the system ANSI code page. A Chinese install
; path would be stored as GBK, and Chrome rejects a host manifest that is
; not UTF-8. Convert with WideCharToMultiByte and write those bytes.
Function CompanionWriteHostManifest
    Push $1
    Push $2
    Push $3
    Push $4
    Push $5
    Push $6
    StrCpy $0 ""
    StrCpy $1 "$INSTDIR\${PRODUCT_EXECUTABLE}"
    ${StrRep} $2 $1 "\" "\\"
    StrCpy $1 '{"name":"${COMPANION_BROWSER_HOST_NAME}","description":"Add the current paper to Companion","path":"'
    StrCpy $1 "$1$2"
    StrCpy $1 '$1","type":"stdio","allowed_origins":["chrome-extension://${COMPANION_BROWSER_EXTENSION_ID}/"]}'
    System::Call 'kernel32::WideCharToMultiByte(i 65001, i 0, w r1, i -1, p 0, i 0, p 0, p 0) i.r2'
    IntCmp $2 2 companion_utf8_len companion_utf8_fail
    companion_utf8_len:
    IntOp $3 $2 - 1
    System::Alloc $2
    Pop $4
    StrCmp $4 "error" companion_utf8_fail
    StrCmp $4 "0" companion_utf8_fail
    System::Call 'kernel32::WideCharToMultiByte(i 65001, i 0, w r1, i -1, p r4, i r2, p 0, p 0) i.r2'
    IntCmp $2 1 companion_utf8_free companion_utf8_free
    ; The path stays in a register. Inlining it into System::Call splits on
    ; commas and quotes, so an install directory like "C:\a,b" never opens.
    StrCpy $6 "$INSTDIR\com.maclaw.companion.json"
    System::Call 'kernel32::CreateFileW(w r6, i 0x40000000, i 0, p 0, i 2, i 0x80, p 0) p.r5'
    StrCmp $5 "error" companion_utf8_free
    StrCmp $5 "0" companion_utf8_free
    StrCmp $5 "-1" companion_utf8_free
    StrCmp $5 "4294967295" companion_utf8_free
    System::Call 'kernel32::WriteFile(p r5, p r4, i r3, *i .r6, p 0) i.r2'
    System::Call 'kernel32::CloseHandle(p r5)'
    StrCmp $2 "0" companion_utf8_badwrite
    StrCmp $6 $3 companion_utf8_ok companion_utf8_badwrite
    companion_utf8_badwrite:
    Delete "$INSTDIR\com.maclaw.companion.json"
    Goto companion_utf8_free
    companion_utf8_ok:
    StrCpy $0 "1"
    companion_utf8_free:
    System::Free $4
    StrCmp $0 "1" companion_utf8_pop
    companion_utf8_fail:
    StrCpy $0 ""
    DetailPrint "浏览器插件：消息通道文件没有写成 UTF-8，已跳过登记。"
    companion_utf8_pop:
    Pop $6
    Pop $5
    Pop $4
    Pop $3
    Pop $2
    Pop $1
FunctionEnd

; $1 is "Google\Chrome" or "Microsoft\Edge". $2 is the update URL to write, or empty.
; HKLM only. An elevated installer must not write HKCU: that hive belongs to
; the elevated account, not necessarily the person who launched setup.
; The per-user tools page writes HKCU later.
Function CompanionRegisterDetectedBrowser
    WriteRegStr HKLM "Software\$1\NativeMessagingHosts\${COMPANION_BROWSER_HOST_NAME}" "" "$INSTDIR\com.maclaw.companion.json"
    StrCmp $2 "" companion_register_no_store
    WriteRegStr HKLM "Software\$1\Extensions\${COMPANION_BROWSER_EXTENSION_ID}" "update_url" "$2"
    DetailPrint "浏览器插件：已登记 $1。首次打开浏览器时确认启用。"
    Goto companion_register_done
    companion_register_no_store:
    DetailPrint "浏览器插件：已为 $1 登记消息通道。商店地址未配置，扩展还不会自动出现。"
    companion_register_done:
FunctionEnd

Function CompanionInstallBrowserPlugins
    Push $0
    Push $1
    Push $2
    Push $3
    Push $5
    Push $6
    DetailPrint "浏览器插件：正在检测已安装的 Chrome、Edge。未安装的不登记。Windows 安装包不处理 Safari。"
    StrCpy $1 "chrome.exe"
    StrCpy $2 "Google\Chrome\Application"
    Call CompanionFindBrowser
    StrCpy $5 $0
    StrCpy $1 "msedge.exe"
    StrCpy $2 "Microsoft\Edge\Application"
    Call CompanionFindBrowser
    StrCpy $6 $0
    StrCmp $5 "" 0 companion_have_browser
    StrCmp $6 "" companion_no_browser companion_have_browser
    companion_no_browser:
    DetailPrint "浏览器插件：未检测到 Chrome 或 Edge，不写消息通道。"
    Goto companion_install_pop
    companion_have_browser:
    Call CompanionWriteHostManifest
    StrCmp $0 "" companion_install_pop
    StrCmp $5 "" companion_skip_chrome
    StrCpy $0 $5
    DetailPrint "浏览器插件：检测到 Google Chrome ($0)"
    StrCpy $1 "Google\Chrome"
    StrCpy $2 "${BROWSER_EXT_CHROME_UPDATE_URL}"
    StrCmp $2 "${COMPANION_CHROME_STORE_UPDATE_URL}" 0 companion_chrome_bad_url
    Goto companion_chrome_register
    companion_chrome_bad_url:
    StrCmp $2 "" companion_chrome_register
    DetailPrint "浏览器插件：Chrome 商店地址不是允许的值，只登记消息通道。"
    StrCpy $2 ""
    companion_chrome_register:
    SetRegView 64
    Call CompanionRegisterDetectedBrowser
    SetRegView 32
    Call CompanionRegisterDetectedBrowser
    SetRegView 64
    Goto companion_after_chrome
    companion_skip_chrome:
    DetailPrint "浏览器插件：未检测到 Google Chrome，跳过。"
    companion_after_chrome:
    StrCmp $6 "" companion_skip_edge
    StrCpy $0 $6
    DetailPrint "浏览器插件：检测到 Microsoft Edge ($0)"
    StrCpy $1 "Microsoft\Edge"
    StrCpy $2 "${BROWSER_EXT_EDGE_UPDATE_URL}"
    StrCmp $2 "${COMPANION_EDGE_STORE_UPDATE_URL}" companion_edge_register companion_edge_try_chrome
    companion_edge_try_chrome:
    StrCmp $2 "" 0 companion_edge_bad_url
    StrCmp "${BROWSER_EXT_CHROME_UPDATE_URL}" "${COMPANION_CHROME_STORE_UPDATE_URL}" 0 companion_edge_register
    StrCpy $2 "${COMPANION_CHROME_STORE_UPDATE_URL}"
    DetailPrint "浏览器插件：Edge 使用 Chrome 商店地址。可能还要打开“允许来自其他应用商店的扩展”。"
    Goto companion_edge_register
    companion_edge_bad_url:
    DetailPrint "浏览器插件：Edge 商店地址不是允许的值，只登记消息通道。"
    StrCpy $2 ""
    companion_edge_register:
    SetRegView 64
    Call CompanionRegisterDetectedBrowser
    SetRegView 32
    Call CompanionRegisterDetectedBrowser
    SetRegView 64
    Goto companion_after_edge
    companion_skip_edge:
    DetailPrint "浏览器插件：未检测到 Microsoft Edge，跳过。"
    companion_after_edge:
    companion_install_pop:
    Pop $6
    Pop $5
    Pop $3
    Pop $2
    Pop $1
    Pop $0
FunctionEnd

Function un.CompanionRemoveBrowserPlugins
    DeleteRegKey HKLM "Software\Google\Chrome\NativeMessagingHosts\${COMPANION_BROWSER_HOST_NAME}"
    DeleteRegKey HKLM "Software\Microsoft\Edge\NativeMessagingHosts\${COMPANION_BROWSER_HOST_NAME}"
    DeleteRegKey HKLM "Software\Google\Chrome\Extensions\${COMPANION_BROWSER_EXTENSION_ID}"
    DeleteRegKey HKLM "Software\Microsoft\Edge\Extensions\${COMPANION_BROWSER_EXTENSION_ID}"
    DeleteRegKey HKCU "Software\Google\Chrome\NativeMessagingHosts\${COMPANION_BROWSER_HOST_NAME}"
    DeleteRegKey HKCU "Software\Microsoft\Edge\NativeMessagingHosts\${COMPANION_BROWSER_HOST_NAME}"
    DeleteRegKey HKCU "Software\Google\Chrome\Extensions\${COMPANION_BROWSER_EXTENSION_ID}"
    DeleteRegKey HKCU "Software\Microsoft\Edge\Extensions\${COMPANION_BROWSER_EXTENSION_ID}"
    Delete "$INSTDIR\com.maclaw.companion.json"
FunctionEnd

Section "uninstall"
    SetShellVarContext all
    # Matches the registry view used by the installer for app-owned entries.
    SetRegView 64
    
    # Kill app if running. The uninstaller runs from a separate un.* code block,
    # so it cannot Call the installer's SilentTaskKill helper; nsExec is used
    # inline for the same reason — it keeps taskkill's console window hidden.
    nsExec::Exec 'taskkill /F /IM "${PRODUCT_EXECUTABLE}"'
    Pop $0
    nsExec::Exec 'taskkill /F /IM "${CLI_EXECUTABLE}"'
    Pop $0
    nsExec::Exec 'taskkill /F /IM "${ACP_BRIDGE_EXECUTABLE}"'
    Pop $0
    nsExec::Exec 'taskkill /F /IM "${GEMINI_ACP_EXECUTABLE}"'
    Pop $0
    IfFileExists "$INSTDIR\${RDPD_EXECUTABLE}" 0 skipRDPDUninstall
        nsExec::Exec '"$INSTDIR\${RDPD_EXECUTABLE}" --service-stop'
        Pop $0
        nsExec::Exec '"$INSTDIR\${RDPD_EXECUTABLE}" --service-uninstall'
        Pop $0
    skipRDPDUninstall:
    nsExec::Exec 'taskkill /F /IM "${RDPD_EXECUTABLE}"'
    Pop $0
    nsExec::Exec 'netsh advfirewall firewall delete rule name="MaClawRDPD LAN 19100"'
    Pop $0
    DeleteRegValue HKCU "Software\Microsoft\Windows\CurrentVersion\Run" "MaClawRDPD"

    # Remove ParsecVDD only on an interactive uninstall AND only if MaClaw installed it.
    # Silent uninstalls (upgrades) keep the virtual display driver intact to avoid flicker.
    IfSilent skipParsecVDDUninstall
    ReadRegStr $R4 HKLM "Software\Microsoft\Windows\CurrentVersion\Uninstall\${INFO_PRODUCTNAME}" "ParsecVDDInstalledByMaClaw"
    StrCmp $R4 "1" 0 skipParsecVDDUninstall
        DetailPrint "Removing Parsec Virtual Display Driver (ParsecVDD)..."
        # NSIS is 32-bit; use Sysnative PowerShell so 64-bit pnputil.exe and Get-WindowsDriver resolve under WOW64.
        StrCpy $R5 "powershell.exe"
        IfFileExists "$WINDIR\Sysnative\WindowsPowerShell\v1.0\powershell.exe" 0 +2
            StrCpy $R5 "$WINDIR\Sysnative\WindowsPowerShell\v1.0\powershell.exe"
        nsExec::ExecToLog `"$R5" -NoProfile -ExecutionPolicy Bypass -Command "Get-PnpDevice -ErrorAction SilentlyContinue | Where-Object { $$_.InstanceId -like 'ROOT\PARSEC\VDA*' -or $$_.FriendlyName -like '*Parsec Virtual Display*' } | ForEach-Object { & '$WINDIR\System32\pnputil.exe' /remove-device $$_.InstanceId | Out-Null }; Get-WindowsDriver -Online -ErrorAction SilentlyContinue | Where-Object { $$_.ProviderName -like '*Parsec*' } | ForEach-Object { & '$WINDIR\System32\pnputil.exe' /delete-driver $$_.Driver /uninstall /force | Out-Null }"`
        Pop $0
    skipParsecVDDUninstall:

    # Drop the plugin registration while the install directory still exists.
    SetRegView 64
    Call un.CompanionRemoveBrowserPlugins
    SetRegView 32
    Call un.CompanionRemoveBrowserPlugins
    SetRegView 64

    # Remove the WebView2 profile only on an interactive uninstall, where the
    # user is present to accept the loss. A silent uninstall (the QuietUninstall
    # String, or an upgrade script) must keep it: that profile holds the
    # logged-in session, layout and other local UI state, and wiping it turns an
    # unattended maintenance run into a forced sign-in.
    IfSilent skipWebviewProfile
    RMDir /r "$APPDATA\${PRODUCT_EXECUTABLE}"
    skipWebviewProfile:

    Delete "$INSTDIR\${PRODUCT_EXECUTABLE}"
    Delete "$INSTDIR\${CLI_EXECUTABLE}"
    Delete "$INSTDIR\${PLUGIN_TEST_EXECUTABLE}"
    Delete "$INSTDIR\${GEMINI_ACP_EXECUTABLE}"
    Delete "$INSTDIR\uninstall.exe"
    # Remove install dir — use /r to handle any leftover files (logs, crash dumps, etc.)
    RMDir /r "$INSTDIR"

    Delete "$SMPROGRAMS\${INFO_PRODUCTNAME}.lnk"
    Delete "$DESKTOP\${INFO_PRODUCTNAME}.lnk"

    # This scheme is owned by MaClaw's installer and must leave with it so an
    # uninstalled client cannot be selected by the browser for invitation URLs.
    DeleteRegKey HKLM "Software\Classes\maclaw"
    !insertmacro FileCompanionVerbTargets FileCompanionRemoveVerb
    # A 32-bit view delete only clears a mistaken write. Registration itself
    # stays in the 64-bit view above.
    SetRegView 32
    !insertmacro FileCompanionVerbTargets FileCompanionRemoveVerb
    SetRegView 64
    System::Call 'shell32::SHChangeNotify(i 0x08000000, i 0, i 0, i 0)'
    RMDir /r "$APPDATA\${INFO_PROJECTNAME}.file-companion"

    DeleteRegKey HKLM "Software\Microsoft\Windows\CurrentVersion\Uninstall\${INFO_PRODUCTNAME}"
    DeleteRegValue HKLM "Software\Microsoft\Windows\CurrentVersion\Run" "${AUTOSTART_REG_NAME}"

    # Ask user if they want to delete user data.
    # A silent uninstall has nobody to ask, and its two callers — the
    # QuietUninstallString and any fleet/maintenance script — must never destroy
    # user data on an unattended run. In-app upgrades no longer uninstall at all
    # (see .onInit), so this only ever guards a deliberate silent removal.
    IfSilent skipUserData
    MessageBox MB_YESNO|MB_ICONQUESTION "$(DeleteUserData)" /SD IDNO IDYES deleteUserData IDNO skipUserData
    
    deleteUserData:
    # Delete user data directories
    DetailPrint "Deleting user data directories..."
    nsExec::ExecToLog 'cmd /c rd /s /q "$PROFILE\.cceasy"'

    # Preserve .maclaw/data, .maclaw/models, config.json and memories.json while cleaning other .maclaw content
    DetailPrint "Cleaning .maclaw while preserving data, models, config.json and memories.json..."
    nsExec::ExecToLog 'powershell.exe -NoProfile -ExecutionPolicy Bypass -Command "$$d=Join-Path $$env:USERPROFILE ''.maclaw''; if(Test-Path $$d){Get-ChildItem $$d -Directory | Where-Object{$$_.Name -notin @(''data'',''models'')} | Remove-Item -Recurse -Force; Get-ChildItem $$d -File | Where-Object{$$_.Name -notin @(''memories.json'',''config.json'')} | Remove-Item -Force}"'

    skipUserData:
SectionEnd

