#Requires -Version 5.1
param(
    [string]$Binary = $env:PASSGO_UPDATE_BINARY,
    [string]$ServiceName = $env:PASSGO_UPDATE_SERVICE
)

$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'

if (-not $Binary) { $Binary = 'passgo-web.exe' }
$target = $ExecutionContext.SessionState.Path.GetUnresolvedProviderPathFromPSPath($Binary)
$directory = Split-Path -Parent $target
if ([IO.Path]::GetExtension($target) -ne '.exe' -or -not [IO.Directory]::Exists($directory) -or [IO.Directory]::Exists($target)) {
    throw "BINARY must name an .exe file in an existing directory: $target"
}

$url = 'https://github.com/rootisgod/passgo-webui/releases/latest/download/passgo-web-windows-amd64.exe'
Write-Host "Checking the latest release for $target"
$checksum = Invoke-RestMethod -UseBasicParsing -Uri "$url.sha256" -TimeoutSec 30
if ($checksum -notmatch '^([0-9a-f]{64})\s+\*?passgo-web-windows-amd64\.exe\s*$') {
    throw 'Invalid release checksum file.'
}
$expected = $Matches[1]
if ([IO.File]::Exists($target) -and (Get-FileHash -LiteralPath $target -Algorithm SHA256).Hash -eq $expected) {
    Write-Host 'PassGo is already up to date.'
    & $target --version
    return
}

# Stage on the destination volume so Replace can keep the original for rollback.
$download = Join-Path $directory ('.passgo-update-' + [guid]::NewGuid().ToString('N') + '.exe')
$backup = "$download.bak"
$restart = $null
try {
    Write-Host 'Downloading the Windows x64 release...'
    Invoke-WebRequest -UseBasicParsing -Uri $url -OutFile $download -TimeoutSec 180
    if ((Get-FileHash -LiteralPath $download -Algorithm SHA256).Hash -ne $expected) {
        throw 'SHA-256 mismatch. The downloaded executable was rejected.'
    }
    $version = & $download --version
    if ($LASTEXITCODE -ne 0 -or $version -notlike 'PassGo Web *') {
        throw 'The new executable failed its version check.'
    }

    if ($ServiceName) {
        $service = Get-Service -Name ([WildcardPattern]::Escape($ServiceName))
        if ($service.Status -eq 'Running') {
            Write-Host "Stopping service $ServiceName..."
            Stop-Service -InputObject $service
            $restart = { Start-Service -InputObject $service }
        } elseif ($service.Status -ne 'Stopped') {
            throw "Cannot update service $ServiceName while its state is $($service.Status)."
        }
    } else {
        # Do not stop other installations that happen to have the same filename.
        $name = [IO.Path]::GetFileNameWithoutExtension($target)
        $running = @(Get-Process -Name ([WildcardPattern]::Escape($name)) -ErrorAction SilentlyContinue |
            Where-Object { $_.Path -eq $target })
        if ($running.Count -gt 1) {
            throw "Multiple instances are using $target. Stop them before updating."
        }
        if ($running.Count -eq 1) {
            $process = $running[0]
            if ($process.SessionId -eq 0) {
                throw 'PassGo is running as a service. Specify SERVICE_NAME to update it.'
            }
            if ($process.SessionId -ne [Diagnostics.Process]::GetCurrentProcess().SessionId) {
                throw 'PassGo is running in another Windows session. Stop it there before updating.'
            }
            $info = Get-CimInstance -ClassName Win32_Process -Filter "ProcessId = $($process.Id)"
            if (-not $info.CommandLine) { throw 'Cannot read the running PassGo command line.' }
            # Strip only argv[0], retaining Windows quoting in the original arguments.
            $arguments = $info.CommandLine -replace '^\s*(?:"[^"]*"|\S+)\s*', ''
            $start = @{ FilePath = $target; WorkingDirectory = $directory; WindowStyle = 'Hidden'; PassThru = $true }
            if ($arguments) { $start.ArgumentList = $arguments }
            Write-Host "Stopping PassGo process $($process.Id)..."
            Stop-Process -InputObject $process -Force
            if (-not $process.WaitForExit(15000)) { throw "Timed out waiting for $target to exit." }
            $restart = {
                $started = Start-Process @start
                if ($started.WaitForExit(1500)) {
                    throw "PassGo exited during startup with code $($started.ExitCode)."
                }
            }
        }
    }

    if ([IO.File]::Exists($target)) {
        [IO.File]::Replace($download, $target, $backup)
    } else {
        [IO.File]::Move($download, $target)
    }
    if ($restart) {
        Write-Host 'Restarting PassGo...'
        & $restart
    }
} catch {
    if ([IO.File]::Exists($backup)) {
        Write-Warning "Restoring the previous executable from $backup"
        [IO.File]::Replace($backup, $target, $download)
    }
    if ($restart -and [IO.File]::Exists($target)) { & $restart }
    throw
} finally {
    if ([IO.File]::Exists($download)) { Remove-Item -LiteralPath $download -Force }
}
if ([IO.File]::Exists($backup)) { Remove-Item -LiteralPath $backup -Force }
Write-Host "Updated $target"
Write-Host $version
