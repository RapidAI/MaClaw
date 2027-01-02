Unicode true

!ifndef INFO_COMPANYNAME
!define INFO_COMPANYNAME "RapidAI"
!endif
!ifndef INFO_PRODUCTNAME
!define INFO_PRODUCTNAME "MaClaw Remote Desktop Service"
!endif
!ifndef INFO_PRODUCTVERSION
!define INFO_PRODUCTVERSION "6.0.0.0"
!endif
!ifndef INFO_COPYRIGHT
!define INFO_COPYRIGHT "Copyright (C) 2026 RapidAI"
!endif
!ifndef PRODUCT_EXECUTABLE
!define PRODUCT_EXECUTABLE "maclaw-rdpd.exe"
!endif
!ifndef ARG_RDPD_AMD64_BINARY
!define ARG_RDPD_AMD64_BINARY "..\..\..\dist\maclaw-rdpd_amd64.exe"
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

!define MUI_ICON "..\icon.ico"
!define MUI_UNICON "..\icon.ico"
!define MUI_ABORTWARNING

!insertmacro MUI_PAGE_WELCOME
!insertmacro MUI_PAGE_DIRECTORY
!insertmacro MUI_PAGE_INSTFILES
!insertmacro MUI_PAGE_FINISH
!insertmacro MUI_UNPAGE_INSTFILES

!insertmacro MUI_LANGUAGE "English"
!insertmacro MUI_LANGUAGE "SimpChinese"

Name "${INFO_PRODUCTNAME}"
OutFile "..\..\..\dist\maclaw-rdpd-Setup.exe"
# Trusted Program Files directory satisfies Windows uiAccess=true signing requirements.
InstallDir "$PROGRAMFILES64\${INFO_COMPANYNAME}\maclaw-rdpd"
ShowInstDetails show
RequestExecutionLevel admin

Section "Install"
    SetOutPath "$INSTDIR"
    # Unconditionally stop and delete any existing MaClawRDPD service (even if
    # it was originally registered under C:\Program Files\RapidAI\MaClaw\) and
    # wait for SCM to release the handle before installing the new binary.
    nsExec::Exec 'sc.exe stop MaClawRDPD'
    Pop $0
    nsExec::Exec 'taskkill /IM ${PRODUCT_EXECUTABLE} /F'
    Pop $0
    Sleep 1000
    nsExec::Exec 'sc.exe delete MaClawRDPD'
    Pop $0
    Sleep 1000
    DeleteRegValue HKCU "Software\Microsoft\Windows\CurrentVersion\Run" "MaClawRDPD"

    File "/oname=${PRODUCT_EXECUTABLE}" "${ARG_RDPD_AMD64_BINARY}"

    # Register and start as an auto-start Windows NT Service (Session 0 supervisor
    # spawns a Session 1+ interactive worker bound to the real WTSActive session).
    nsExec::ExecToLog '"$INSTDIR\${PRODUCT_EXECUTABLE}" --service-install --listen 0.0.0.0:19100'
    nsExec::Exec 'netsh advfirewall firewall delete rule name="MaClawRDPD LAN 19100"'
    Pop $0
    nsExec::Exec 'netsh advfirewall firewall add rule name="MaClawRDPD LAN 19100" dir=in action=allow protocol=TCP localport=19100 profile=any remoteip=localsubnet'
    Pop $0
    nsExec::Exec 'netsh advfirewall firewall delete rule name="MaClawRDPD WebRTC UDP"'
    Pop $0
    nsExec::Exec 'netsh advfirewall firewall add rule name="MaClawRDPD WebRTC UDP" dir=in action=allow program="$INSTDIR\${PRODUCT_EXECUTABLE}" protocol=UDP profile=any'
    Pop $0
    nsExec::ExecToLog '"$INSTDIR\${PRODUCT_EXECUTABLE}" --service-start'
    WriteUninstaller "$INSTDIR\uninstall.exe"

    WriteRegStr HKLM "Software\Microsoft\Windows\CurrentVersion\Uninstall\${INFO_PRODUCTNAME}" "DisplayName" "${INFO_PRODUCTNAME}"
    WriteRegStr HKLM "Software\Microsoft\Windows\CurrentVersion\Uninstall\${INFO_PRODUCTNAME}" "UninstallString" '"$INSTDIR\uninstall.exe"'
    WriteRegStr HKLM "Software\Microsoft\Windows\CurrentVersion\Uninstall\${INFO_PRODUCTNAME}" "InstallLocation" "$INSTDIR"
    WriteRegStr HKLM "Software\Microsoft\Windows\CurrentVersion\Uninstall\${INFO_PRODUCTNAME}" "DisplayVersion" "${INFO_PRODUCTVERSION}"
SectionEnd

Section "Uninstall"
    IfFileExists "$INSTDIR\${PRODUCT_EXECUTABLE}" 0 +3
      nsExec::ExecToLog '"$INSTDIR\${PRODUCT_EXECUTABLE}" --service-stop'
      nsExec::ExecToLog '"$INSTDIR\${PRODUCT_EXECUTABLE}" --service-uninstall'
    nsExec::Exec 'netsh advfirewall firewall delete rule name="MaClawRDPD LAN 19100"'
    Pop $0
    nsExec::Exec 'netsh advfirewall firewall delete rule name="MaClawRDPD WebRTC UDP"'
    Pop $0
    nsExec::ExecToLog 'taskkill /IM ${PRODUCT_EXECUTABLE} /F'
    DeleteRegValue HKCU "Software\Microsoft\Windows\CurrentVersion\Run" "MaClawRDPD"
    DeleteRegKey HKLM "Software\Microsoft\Windows\CurrentVersion\Uninstall\${INFO_PRODUCTNAME}"
    Delete "$INSTDIR\${PRODUCT_EXECUTABLE}"
    Delete "$INSTDIR\uninstall.exe"
    RMDir "$INSTDIR"
SectionEnd
