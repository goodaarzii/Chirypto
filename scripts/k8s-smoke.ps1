param(
    [string]$Context = 'kind-chirypto',
    [string]$BaseUrl = 'https://localhost:8443'
)

$ErrorActionPreference = 'Stop'
$curlCommand = Get-Command 'curl.exe' -ErrorAction SilentlyContinue
if ($null -eq $curlCommand) {
    $curlCommand = Get-Command 'curl' -ErrorAction SilentlyContinue
}
if ($null -eq $curlCommand) {
    throw 'curl is required for the HTTPS ingress smoke test.'
}
$curlExecutable = $curlCommand.Source
$nullOutput = if ([System.Environment]::OSVersion.Platform -eq [System.PlatformID]::Win32NT) { 'NUL' } else { '/dev/null' }
if (-not (Get-Command go -ErrorAction SilentlyContinue)) {
    throw 'go is required for the authenticated local WSS smoke test.'
}

function Invoke-Checked {
    param(
        [Parameter(Mandatory = $true)][string]$Executable,
        [Parameter(Mandatory = $true)][string[]]$Arguments
    )
    & $Executable @Arguments
    if ($LASTEXITCODE -ne 0) {
        throw "$Executable failed with exit code $LASTEXITCODE"
    }
}

function Get-HttpStatus {
    param(
        [Parameter(Mandatory = $true)][string[]]$CurlArguments,
        [Parameter(Mandatory = $true)][string]$Description
    )
    $status = & $curlExecutable @CurlArguments
    if ($LASTEXITCODE -ne 0) {
        throw "$Description request failed at the transport layer."
    }
    return ($status | Out-String).Trim()
}

function Get-ExpectedHttpStatus {
    param(
        [Parameter(Mandatory = $true)][string[]]$CurlArguments,
        [Parameter(Mandatory = $true)][string]$Description,
        [Parameter(Mandatory = $true)][string]$ExpectedStatus,
        [int]$Attempts = 5
    )
    for ($attempt = 1; $attempt -le $Attempts; $attempt++) {
        $status = Get-HttpStatus -CurlArguments $CurlArguments -Description $Description
        if ($status -eq $ExpectedStatus) {
            return $status
        }
        if ($status -notin @('502', '503', '504') -or $attempt -eq $Attempts) {
            throw "$Description returned HTTP $status, expected $ExpectedStatus."
        }
        Start-Sleep -Seconds 2
    }
}

foreach ($workload in @('api', 'market-query', 'collector', 'realtime', 'alertworker')) {
    Invoke-Checked 'kubectl' @('--context', $Context, '--namespace', 'chirypto-app', 'rollout', 'status', "deployment/chirypto-$workload", '--timeout=5m')
}
foreach ($dependency in @('postgres', 'redis', 'nats')) {
    Invoke-Checked 'kubectl' @('--context', $Context, '--namespace', 'chirypto-data', 'rollout', 'status', "statefulset/chirypto-$dependency", '--timeout=5m')
}

$healthStatus = Get-ExpectedHttpStatus -CurlArguments @(
    '-k', '--silent', '--show-error', '--output', $nullOutput, '--write-out', '%{http_code}', "$BaseUrl/health/ready"
) -Description 'HTTPS readiness' -ExpectedStatus '200'

$marketStatus = Get-ExpectedHttpStatus -CurlArguments @(
    '-k', '--silent', '--show-error', '--output', $nullOutput, '--write-out', '%{http_code}', "$BaseUrl/api/v1/market/overview?quote_currency=USD"
) -Description 'Public API market overview' -ExpectedStatus '200'

$websocketStatus = Get-ExpectedHttpStatus -CurlArguments @(
    '-k', '--silent', '--show-error', '--http1.1', '--output', $nullOutput, '--write-out', '%{http_code}',
    '--header', 'Origin: https://localhost:8443',
    '--header', 'Connection: Upgrade',
    '--header', 'Upgrade: websocket',
    '--header', 'Sec-WebSocket-Version: 13',
    '--header', 'Sec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==',
    "$BaseUrl/ws"
) -Description 'Unauthenticated WSS ingress route without a browser ticket' -ExpectedStatus '401'

Write-Output 'HTTPS API and readiness routes passed; WSS TLS/upgrade reached the Realtime handler, which correctly rejected the unauthenticated local handshake.'

$runtimeSecretJson = & kubectl --context $Context --namespace chirypto-app get secret chirypto-runtime --output=json
if ($LASTEXITCODE -ne 0) {
    throw 'Could not read the local smoke credential Secret.'
}
$tlsSecretJson = & kubectl --context $Context --namespace chirypto-app get secret chirypto-local-tls --output=json
if ($LASTEXITCODE -ne 0) {
    throw 'Could not read the local ingress TLS certificate Secret.'
}
try {
    $runtimeSecret = ($runtimeSecretJson -join "`n") | ConvertFrom-Json
    $tlsSecret = ($tlsSecretJson -join "`n") | ConvertFrom-Json
    $encodedPassword = $runtimeSecret.data.PSObject.Properties['CHIRYPTO_K8S_SMOKE_PASSWORD']
    $tlsCertificate = $tlsSecret.data.PSObject.Properties['tls.crt']
    if ($null -eq $encodedPassword -or $null -eq $tlsCertificate) {
        throw 'Required Secret data was unavailable.'
    }
    $smokePassword = [Text.Encoding]::UTF8.GetString([Convert]::FromBase64String([string]$encodedPassword.Value))
    $tlsCertificateBase64 = [string]$tlsCertificate.Value
}
catch {
    throw 'Could not prepare local WSS smoke credentials; no secret values were displayed.'
}

$previousSmokePassword = $env:CHIRYPTO_K8S_SMOKE_PASSWORD
$previousTLSCertificate = $env:CHIRYPTO_K8S_SMOKE_TLS_CERT_B64
try {
    $env:CHIRYPTO_K8S_SMOKE_PASSWORD = $smokePassword
    $env:CHIRYPTO_K8S_SMOKE_TLS_CERT_B64 = $tlsCertificateBase64
    Push-Location (Split-Path -Parent $PSScriptRoot)
    try {
        & go run './cmd/k8swsssmoke' '-base-url' $BaseUrl
        if ($LASTEXITCODE -ne 0) {
            throw 'Authenticated browser WSS smoke check failed; no credential values were displayed.'
        }
    }
    finally {
        Pop-Location
    }
}
finally {
    $env:CHIRYPTO_K8S_SMOKE_PASSWORD = $previousSmokePassword
    $env:CHIRYPTO_K8S_SMOKE_TLS_CERT_B64 = $previousTLSCertificate
}