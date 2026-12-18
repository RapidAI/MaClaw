$ErrorActionPreference = 'Stop'

$env:IDF_PATH = 'C:\esp\v6.0.2\esp-idf'
$env:IDF_TOOLS_PATH = 'C:\Users\ma139\.espressif'
$env:IDF_PYTHON_ENV_PATH = 'C:\Users\ma139\.espressif\python_env\idf6.0_py3.11_env'
$env:ESP_IDF_VERSION = '6.0.2'

$toolPaths = @(
    'C:\Users\ma139\.espressif\tools\xtensa-esp-elf\esp-15.2.0_20251204\xtensa-esp-elf\bin',
    'C:\Users\ma139\.espressif\tools\ninja\1.12.1',
    'C:\Users\ma139\.espressif\tools\cmake\4.0.3\bin',
    'C:\Users\ma139\.espressif\python_env\idf6.0_py3.11_env\Scripts',
    'C:\esp\v6.0.2\esp-idf\tools'
)
$env:PATH = ($toolPaths -join ';') + ';' + $env:PATH

Set-Location 'F:\workprj\MaClaw\buddy\firmware'
& "$env:IDF_PYTHON_ENV_PATH\Scripts\python.exe" "$env:IDF_PATH\tools\idf.py" `
    -B build-nv3023 `
    -D SDKCONFIG=F:/workprj/MaClaw/buddy/firmware/sdkconfig.nv3023 `
    -D "SDKCONFIG_DEFAULTS=sdkconfig.defaults;build/nv3023/nv3023.defaults" `
    build
exit $LASTEXITCODE
