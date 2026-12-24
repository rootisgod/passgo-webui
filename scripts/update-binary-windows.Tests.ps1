# Run with Invoke-Pester .\scripts\update-binary-windows.Tests.ps1
# Use a real local build for --version. No network or service access is needed.
Describe 'Windows binary update' {
    BeforeAll {
        $updaterPath = Join-Path $PSScriptRoot 'update-binary-windows.ps1'
        $releasePath = Join-Path $TestDrive 'release.exe'
        Push-Location (Split-Path -Parent $PSScriptRoot)
        try {
            go build -o $releasePath ./cmd/server
            if ($LASTEXITCODE -ne 0) { throw 'Failed to build test executable' }
        } finally { Pop-Location }
        $releaseHash = (Get-FileHash -LiteralPath $releasePath).Hash
        $installPath = Join-Path $TestDrive 'test copy.exe'
        $updateArgs = @{ Binary = $installPath; ServiceName = 'passgo-web-test-fixture' }
    }

    BeforeEach {
        [IO.File]::WriteAllText($installPath, 'previous')
        $serviceEvents = [Collections.Generic.List[string]]::new()
        $serviceStatus = 'Running'
        Mock Invoke-RestMethod { "$releaseHash  passgo-web-windows-amd64.exe" }
        Mock Invoke-WebRequest { Copy-Item -LiteralPath $releasePath -Destination $OutFile }
        Mock Get-Service {
            $service = [System.ServiceProcess.ServiceController]::new($Name[0])
            $service | Add-Member -NotePropertyName Status -NotePropertyValue $serviceStatus -Force
            $service
        }
        Mock Stop-Service { $serviceEvents.Add('stop') }
        Mock Start-Service { $serviceEvents.Add('start') }
    }

    AfterEach {
        @(Get-ChildItem -LiteralPath $TestDrive -Filter '.passgo-update-*' -Force).Count | Should Be 0
    }

    It 'installs a new copy without disturbing a same-named process elsewhere' {
        $newPath = Join-Path $TestDrive 'new copy.exe'
        Mock Get-Process { [pscustomobject]@{ Path = Join-Path $TestDrive 'other\new copy.exe' } }
        Mock Stop-Process { throw 'Unexpected process stop' }
        Mock Start-Process { throw 'Unexpected process start' }
        & $updaterPath -Binary $newPath -ServiceName ''
        (Get-FileHash -LiteralPath $newPath).Hash | Should Be $releaseHash
        $serviceEvents.Count | Should Be 0
    }

    It 'refuses to move a running server to another Windows session' {
        Mock Get-Process { [pscustomobject]@{ Path = $installPath; SessionId = -1 } }
        { & $updaterPath -Binary $installPath -ServiceName '' } | Should Throw 'another Windows session'
        [IO.File]::ReadAllText($installPath) | Should Be 'previous'
    }

    It 'restarts a running service only once across repeated updates' {
        & $updaterPath @updateArgs
        & $updaterPath @updateArgs
        (Get-FileHash -LiteralPath $installPath).Hash | Should Be $releaseHash
        ($serviceEvents -join ',') | Should Be 'stop,start'
        Assert-MockCalled Invoke-WebRequest -Times 1 -Exactly -Scope It
    }

    It 'leaves a stopped installation stopped' {
        $serviceStatus = 'Stopped'
        & $updaterPath @updateArgs
        (Get-FileHash -LiteralPath $installPath).Hash | Should Be $releaseHash
        $serviceEvents.Count | Should Be 0
    }

    It 'rejects a bad download before touching the installation' {
        Mock Invoke-WebRequest { [IO.File]::WriteAllText($OutFile, 'corrupt') }
        { & $updaterPath @updateArgs } | Should Throw 'SHA-256 mismatch'
        [IO.File]::ReadAllText($installPath) | Should Be 'previous'
        $serviceEvents.Count | Should Be 0
    }

    It 'cleans up a partial download without stopping the service' {
        Mock Invoke-WebRequest {
            [IO.File]::WriteAllText($OutFile, 'partial')
            throw 'connection lost'
        }
        { & $updaterPath @updateArgs } | Should Throw 'connection lost'
        [IO.File]::ReadAllText($installPath) | Should Be 'previous'
        $serviceEvents.Count | Should Be 0
    }

    It 'restores the original file and restarts it when the new service fails' {
        Mock Start-Service {
            if ((Get-FileHash -LiteralPath $installPath).Hash -eq $releaseHash) {
                $serviceEvents.Add('start-new')
                throw 'startup failed'
            }
            $serviceEvents.Add('start-old')
        }
        { & $updaterPath @updateArgs } | Should Throw 'startup failed'
        [IO.File]::ReadAllText($installPath) | Should Be 'previous'
        ($serviceEvents -join ',') | Should Be 'stop,start-new,start-old'
    }
}
