$ErrorActionPreference = 'Stop'

$composeConfig = docker compose config --format json
if ($LASTEXITCODE -ne 0) {
    throw 'Unable to load the resolved Compose configuration.'
}

$natsEnvironment = ($composeConfig | ConvertFrom-Json).services.nats.environment
$natsUser = [string]$natsEnvironment.CHIRYPTO_NATS_USER
$natsPassword = [string]$natsEnvironment.CHIRYPTO_NATS_PASSWORD
if ([string]::IsNullOrWhiteSpace($natsUser) -or [string]::IsNullOrWhiteSpace($natsPassword)) {
    throw 'NATS credentials are missing from the resolved Compose configuration.'
}

$previousNatsUser = $env:NATS_USER
$previousNatsPassword = $env:NATS_PASSWORD
try {
    $env:NATS_USER = $natsUser
    $env:NATS_PASSWORD = $natsPassword

    & go run 'github.com/nats-io/natscli/nats@v0.5.2' '--no-context' '--server=nats://localhost:4222' 'stream' 'ls'
    if ($LASTEXITCODE -ne 0) {
        throw 'NATS CLI could not authenticate or list JetStream streams.'
    }
}
finally {
    if ($null -eq $previousNatsUser) {
        Remove-Item Env:NATS_USER -ErrorAction SilentlyContinue
    }
    else {
        $env:NATS_USER = $previousNatsUser
    }

    if ($null -eq $previousNatsPassword) {
        Remove-Item Env:NATS_PASSWORD -ErrorAction SilentlyContinue
    }
    else {
        $env:NATS_PASSWORD = $previousNatsPassword
    }
}