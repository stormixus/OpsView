# Run only inside a disposable Windows CI VM. Uses a fresh profile and
# intentionally installs a failed probe to exercise Inno rollback.
$ErrorActionPreference = 'Stop'
if ($env:GITHUB_ACTIONS -ne 'true' -or !$env:RUNNER_TEMP) { throw 'CI only' }
$dest = Join-Path $env:RUNNER_TEMP 'OpsAgentQA'
if (Test-Path $dest) { throw 'Expected clean installation path' }
$env:APPDATA = Join-Path $env:RUNNER_TEMP 'AgentProfile'
New-Item -ItemType Directory $env:APPDATA | Out-Null
function Build-Installer {
    & "${env:ProgramFiles(x86)}\Inno Setup 6\ISCC.exe" '/DMyAppVersion=0.0.1' installer.iss
    if ($LASTEXITCODE) { throw 'ISCC failed' }
}
function Invoke-TestInstall {
    $p = Start-Process .\opsview-agent-setup.exe -ArgumentList "/VERYSILENT /SUPPRESSMSGBOXES /NORESTART /DIR=`"$dest`"" -PassThru
    if (!$p.WaitForExit(60000)) { throw 'Setup timeout' }
    return $p.ExitCode
}
function Stop-TestAgent {
    Get-Process opsview-agent -ErrorAction SilentlyContinue | Where-Object { $_.Path -eq "$dest\opsview-agent.exe" } | Stop-Process -Force
}
function Assert-Agent {
    Start-Sleep 4
    $p = Get-Process opsview-agent | Where-Object { $_.Path -eq "$dest\opsview-agent.exe" }
    if (!$p) { throw 'Installed agent not running' }
}
try {
    Build-Installer
    $hash = (Get-FileHash .\opsview-agent.exe).Hash
    if ((Invoke-TestInstall) -ne 0) { throw 'Clean setup failed' }
    Assert-Agent
    if (!(Test-Path "$dest\opsview-panel.exe")) { throw 'Panel missing' }
    Stop-TestAgent
    # Stand-in for a new executable that fails before opening the tray.
    $probe = Join-Path $env:RUNNER_TEMP 'failure.go'
    'package main; import "os"; func main(){os.Exit(11)}' | Set-Content -Encoding ascii $probe
    go build -o opsview-agent.exe $probe
    if ($LASTEXITCODE) { throw 'Failure fixture build failed' }
    Build-Installer
    if ((Invoke-TestInstall) -eq 0) { throw 'Bad agent accepted' }
    if ((Get-FileHash "$dest\opsview-agent.exe").Hash -ne $hash) { throw 'Rollback hash mismatch' }
    Assert-Agent
    Write-Host 'Restored previous executable and confirmed restart'
} finally { Stop-TestAgent }
