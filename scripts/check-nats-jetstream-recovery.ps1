$ErrorActionPreference = 'Stop'

$image = 'nats:2.15.3-alpine'
$suffix = [Guid]::NewGuid().ToString('N')
$containerName = 'chirypto-nats-recovery-' + $suffix
$volumeName = 'chirypto-nats-recovery-' + $suffix
$streamName = 'CHIRYPTO_RECOVERY_' + $suffix.ToUpperInvariant()
$subject = 'chirypto.recovery.' + $suffix
$containerCreated = $false
$volumeCreated = $false
$repositoryRoot = [System.IO.Path]::GetFullPath((Join-Path $PSScriptRoot '..'))
$recoveryCheck = Join-Path $PSScriptRoot 'nats-recovery-check.go'

function Invoke-RecoveryDocker {
    param(
        [Parameter(Mandatory = $true)]
        [string]$Stage,

        [Parameter(Mandatory = $true)]
        [string[]]$Arguments,

        [switch]$CaptureOutput
    )

    if ($CaptureOutput) {
        $output = & docker @Arguments
    }
    else {
        & docker @Arguments | Out-Null
    }
    if ($LASTEXITCODE -ne 0) {
        throw "NATS JetStream recovery test failed during $Stage (exit code $LASTEXITCODE)."
    }
    if ($CaptureOutput) {
        return $output
    }
}

function Start-RecoveryNatsContainer {
    Invoke-RecoveryDocker -Stage 'temporary broker startup' -Arguments @(
        'run', '--detach', '--name', $containerName,
        '--publish', '127.0.0.1::4222',
        '--mount', "type=volume,source=$volumeName,target=/data",
        $image, '--jetstream', '--store_dir=/data', '--port=4222', '--http_port=8222', '--name=chirypto-nats-recovery-test') | Out-Null
    $script:containerCreated = $true

    $ready = $false
    for ($attempt = 0; $attempt -lt 60; $attempt++) {
        & docker exec $containerName sh -ec 'wget -q -O /dev/null "http://127.0.0.1:8222/healthz?js-enabled-only=true"' | Out-Null
        if ($LASTEXITCODE -eq 0) {
            $ready = $true
            break
        }
        Start-Sleep -Seconds 1
    }
    if (-not $ready) {
        throw 'The isolated JetStream server did not become ready within 60 seconds.'
    }
}

function Get-RecoveryNatsUrl {
    $bindings = Invoke-RecoveryDocker -Stage 'loopback port lookup' -CaptureOutput -Arguments @('port', $containerName, '4222/tcp')
    $loopbackBindings = @($bindings | Where-Object { $_ -match '^127\.0\.0\.1:' } | Select-Object -First 1)
    if ($loopbackBindings.Count -ne 1) {
        throw 'Docker did not publish the temporary NATS test port on loopback only.'
    }
    $hostPort = ($loopbackBindings[0] -split ':')[-1]
    return "nats://127.0.0.1:$hostPort"
}

function Invoke-RecoveryProbe {
    param(
        [Parameter(Mandatory = $true)]
        [string]$Action,

        [Parameter(Mandatory = $true)]
        [string]$ServerUrl
    )

    Push-Location $repositoryRoot
    try {
        & go run $recoveryCheck $Action $ServerUrl $streamName $subject
        if ($LASTEXITCODE -ne 0) {
            throw "The NATS recovery probe '$Action' failed (exit code $LASTEXITCODE)."
        }
    }
    finally {
        Pop-Location
    }
}

try {
    Invoke-RecoveryDocker -Stage 'temporary volume creation' -CaptureOutput -Arguments @('volume', 'create', $volumeName) | Out-Null
    $volumeCreated = $true

    Start-RecoveryNatsContainer
    Invoke-RecoveryProbe -Action 'publish' -ServerUrl (Get-RecoveryNatsUrl)

    Invoke-RecoveryDocker -Stage 'first broker stop' -Arguments @('stop', '--time', '10', $containerName) | Out-Null
    Invoke-RecoveryDocker -Stage 'first container removal' -Arguments @('rm', $containerName) | Out-Null
    $containerCreated = $false

    Start-RecoveryNatsContainer
    Invoke-RecoveryProbe -Action 'verify' -ServerUrl (Get-RecoveryNatsUrl)

    Write-Output 'JetStream persistence recovery passed after recreating the NATS container with its isolated named volume.'
    Write-Output 'The test used a unique temporary stream, synthetic data, and a loopback-only random port; it did not access the Compose NATS service or nats_data volume.'
}
finally {
    if ($containerCreated) {
        & docker 'rm' '--force' $containerName | Out-Null
        if ($LASTEXITCODE -ne 0) {
            Write-Warning 'The isolated NATS test container did not clean up automatically; inspect only this generated test container.'
        }
    }
    if ($volumeCreated) {
        & docker 'volume' 'rm' $volumeName | Out-Null
        if ($LASTEXITCODE -ne 0) {
            Write-Warning 'The isolated NATS test volume did not clean up automatically; inspect only this generated test volume.'
        }
    }
}