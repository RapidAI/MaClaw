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
    # Stop any running user-session maclaw-rdpd before replacing the binary.
    nsExec::ExecToLog 'taskkill /IM ${PRODUCT_EXECUTABLE} /F'
    File "/oname=${PRODUCT_EXECUTABLE}" "${ARG_RDPD_AMD64_BINARY}"

    # Register interactive user-session autostart (avoids Session 0 black screen).
    WriteRegStr HKCU "Software\Microsoft\Windows\CurrentVersion\Run" "MaClawRDPD" '"$INSTDIR\${PRODUCT_EXECUTABLE}"'
    WriteUninstaller "$INSTDIR\uninstall.exe"

    WriteRegStr HKLM "Software\Microsoft\Windows\CurrentVersion\Uninstall\${INFO_PRODUCTNAME}" "DisplayName" "${INFO_PRODUCTNAME}"
    WriteRegStr HKLM "Software\Microsoft\Windows\CurrentVersion\Uninstall\${INFO_PRODUCTNAME}" "UninstallString" '"$INSTDIR\uninstall.exe"'
    WriteRegStr HKLM "Software\Microsoft\Windows\CurrentVersion\Uninstall\${INFO_PRODUCTNAME}" "InstallLocation" "$INSTDIR"
    WriteRegStr HKLM "Software\Microsoft\Windows\CurrentVersion\Uninstall\${INFO_PRODUCTNAME}" "DisplayVersion" "${INFO_PRODUCTVERSION}"
SectionEnd

Section "Uninstall"
    nsExec::ExecToLog 'taskkill /IM ${PRODUCT_EXECUTABLE} /F'
    DeleteRegValue HKCU "Software\Microsoft\Windows\CurrentVersion\Run" "MaClawRDPD"
    DeleteRegKey HKLM "Software\Microsoft\Windows\CurrentVersion\Uninstall\${INFO_PRODUCTNAME}"
    Delete "$INSTDIR\${PRODUCT_EXECUTABLE}"
    Delete "$INSTDIR\uninstall.exe"
    RMDir "$INSTDIR"
SectionEnd
