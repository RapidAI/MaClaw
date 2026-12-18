# Parses the buddy flash helpers without executing them, so a syntax slip in an
# edited script is caught before a flash run (the real run is destructive-ish).
$files = @(
    'F:\workprj\MaClaw\buddy\tools\flash-buddy.ps1',
    'F:\workprj\MaClaw\buddy\tools\flash-when-free.ps1',
    'F:\workprj\MaClaw\buddy\tools\flash-and-restart-gui.ps1'
)
$bad = 0
foreach ($f in $files) {
    $tokens = $null
    $errors = $null
    [void][System.Management.Automation.Language.Parser]::ParseFile($f, [ref]$tokens, [ref]$errors)
    if ($errors.Count -gt 0) {
        $bad++
        Write-Output ("FAIL {0}" -f (Split-Path -Leaf $f))
        foreach ($e in $errors) { Write-Output ("   " + $e.Message) }
    } else {
        Write-Output ("OK   {0}" -f (Split-Path -Leaf $f))
    }
}
exit $bad
