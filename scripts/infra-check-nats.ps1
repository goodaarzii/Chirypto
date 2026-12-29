$ErrorActionPreference = 'Stop'

function New-NATSURL([string]$user, [string]$password, [string]$port) {
    $escapedUser = [uri]::EscapeDataString($user)
    $escapedPassword = [uri]::EscapeDataString($password)
    return "nats://${escapedUser}:${escapedPassword}@localhost:${port}"
}

$composeConfig = docker compose config --format json
if ($LASTEXITCODE -ne 0) {
    throw 'Unable to load the resolved Compose configuration.'
}

$natsService = ($composeConfig | ConvertFrom-Json).services.nats
$natsEnvironment = $natsService.environment
$natsPort = [string]($natsService.ports | Where-Object { $_.target -eq 4222 -and $_.host_ip -eq '127.0.0.1' } | Select-Object -First 1 -ExpandProperty published)
if ([string]::IsNullOrWhiteSpace($natsPort)) {
    throw 'The NATS host port is missing from the resolved Compose configuration.'
}
$natsUser = [string]$natsEnvironment.CHIRYPTO_NATS_USER
$natsPassword = [string]$natsEnvironment.CHIRYPTO_NATS_PASSWORD
$apiPassword = [string]$natsEnvironment.CHIRYPTO_NATS_API_PASSWORD
$marketDataPassword = [string]$natsEnvironment.CHIRYPTO_NATS_MARKETDATA_PASSWORD
$realtimePassword = [string]$natsEnvironment.CHIRYPTO_NATS_REALTIME_PASSWORD
$alertWorkerPassword = [string]$natsEnvironment.CHIRYPTO_NATS_ALERTWORKER_PASSWORD
if ([string]::IsNullOrWhiteSpace($natsUser) -or [string]::IsNullOrWhiteSpace($natsPassword) -or
    [string]::IsNullOrWhiteSpace($apiPassword) -or [string]::IsNullOrWhiteSpace($marketDataPassword) -or
    [string]::IsNullOrWhiteSpace($realtimePassword) -or [string]::IsNullOrWhiteSpace($alertWorkerPassword)) {
    throw 'NATS credentials are missing from the resolved Compose configuration.'
}
$natsPasswords = @($natsPassword, $apiPassword, $marketDataPassword, $realtimePassword, $alertWorkerPassword)
for ($left = 0; $left -lt $natsPasswords.Length; $left++) {
    for ($right = $left + 1; $right -lt $natsPasswords.Length; $right++) {
        if ([string]::Equals($natsPasswords[$left], $natsPasswords[$right], [System.StringComparison]::Ordinal)) {
            throw 'NATS operator and service passwords must be individually configured and unique.'
        }
    }
}

$testEnvironmentNames = @(
    'CHIRYPTO_TEST_NATS_ADMIN_URL',
    'CHIRYPTO_TEST_NATS_API_URL',
    'CHIRYPTO_TEST_NATS_MARKETDATA_URL',
    'CHIRYPTO_TEST_NATS_REALTIME_URL',
    'CHIRYPTO_TEST_NATS_ALERTWORKER_URL'
)
$previousTestEnvironment = @{}
foreach ($name in $testEnvironmentNames) {
    $previousTestEnvironment[$name] = [Environment]::GetEnvironmentVariable($name, 'Process')
}

$previousNatsUser = $env:NATS_USER
$previousNatsPassword = $env:NATS_PASSWORD
try {
    $env:NATS_USER = $natsUser
    $env:NATS_PASSWORD = $natsPassword

    & go run 'github.com/nats-io/natscli/nats@v0.5.2' '--no-context' "--server=nats://localhost:$natsPort" 'stream' 'ls'
    if ($LASTEXITCODE -ne 0) {
        throw 'NATS CLI could not authenticate or list JetStream streams.'
    }

    $env:CHIRYPTO_TEST_NATS_ADMIN_URL = New-NATSURL $natsUser $natsPassword $natsPort
    $env:CHIRYPTO_TEST_NATS_API_URL = New-NATSURL 'chirypto_api' $apiPassword $natsPort
    $env:CHIRYPTO_TEST_NATS_MARKETDATA_URL = New-NATSURL 'chirypto_marketdata' $marketDataPassword $natsPort
    $env:CHIRYPTO_TEST_NATS_REALTIME_URL = New-NATSURL 'chirypto_realtime' $realtimePassword $natsPort
    $env:CHIRYPTO_TEST_NATS_ALERTWORKER_URL = New-NATSURL 'chirypto_alertworker' $alertWorkerPassword $natsPort

    & go test './internal/platform/messaging' '-run=^TestLocalNATSServicePermissions$' '-count=1'
    if ($LASTEXITCODE -ne 0) {
        throw 'NATS service permission integration checks failed.'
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

    foreach ($name in $testEnvironmentNames) {
        $previousValue = $previousTestEnvironment[$name]
        if ($null -eq $previousValue) {
            Remove-Item "Env:$name" -ErrorAction SilentlyContinue
        }
        else {
            [Environment]::SetEnvironmentVariable($name, $previousValue, 'Process')
        }
    }
}