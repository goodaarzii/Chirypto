param(
    [switch]$SkipImageBuild,
    [switch]$SkipLocalImageLoad,
    [string[]]$AdditionalValues = @(),
    [string]$ClusterName = 'chirypto'
)

$ErrorActionPreference = 'Stop'
$ProjectRoot = Split-Path -Parent $PSScriptRoot
$Context = "kind-$ClusterName"
$AppNamespace = 'chirypto-app'
$DataNamespace = 'chirypto-data'
$ReleaseName = 'chirypto'
$ChartPath = Join-Path $ProjectRoot 'deploy\helm\chirypto'
$ValuesPath = Join-Path $ChartPath 'values-local.yaml'
$ClusterConfig = Join-Path $ProjectRoot 'deploy\kubernetes\kind.yaml'
$TraefikValuesPath = Join-Path $ProjectRoot 'deploy\kubernetes\traefik-values.yaml'
$EnvPath = Join-Path $ProjectRoot '.env'
$TraefikChart = 'traefik'
$TraefikRepository = 'https://traefik.github.io/charts'

if (Get-Command go -ErrorAction SilentlyContinue) {
    $GoBin = Join-Path (go env GOPATH) 'bin'
    if (Test-Path -LiteralPath $GoBin -PathType Container) {
        $env:PATH = "$GoBin;$env:PATH"
    }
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

function Assert-LocalEnvironment {
    if (-not (Test-Path -LiteralPath $EnvPath -PathType Leaf)) {
        throw 'Create the ignored root .env from .env.example and replace all credential placeholders before deploying.'
    }

    $values = @{}
    foreach ($line in [System.IO.File]::ReadAllLines($EnvPath)) {
        $trimmed = $line.Trim()
        if ($trimmed.Length -eq 0 -or $trimmed.StartsWith('#')) {
            continue
        }
        $separator = $trimmed.IndexOf('=')
        if ($separator -lt 1) {
            throw 'The local .env contains a line that is not KEY=VALUE; no values were displayed.'
        }
        $key = $trimmed.Substring(0, $separator)
        if ($values.ContainsKey($key)) {
            throw "The local .env contains a duplicate key ($key); no values were displayed."
        }
        $values[$key] = $trimmed.Substring($separator + 1)
    }

    $required = @(
        'CHIRYPTO_POSTGRES_ADMIN_PASSWORD',
        'CHIRYPTO_APP_DB_PASSWORD',
        'CHIRYPTO_MARKET_DB_PASSWORD',
        'CHIRYPTO_ALERT_DB_PASSWORD',
        'CHIRYPTO_REDIS_PASSWORD',
        'CHIRYPTO_NATS_USER',
        'CHIRYPTO_NATS_PASSWORD',
        'CHIRYPTO_NATS_API_PASSWORD',
        'CHIRYPTO_NATS_MARKETDATA_PASSWORD',
        'CHIRYPTO_NATS_REALTIME_PASSWORD',
        'CHIRYPTO_NATS_ALERTWORKER_PASSWORD'
    )
    foreach ($key in $required) {
        if (-not $values.ContainsKey($key) -or [string]::IsNullOrWhiteSpace($values[$key]) -or $values[$key] -match '(?i)replace-with') {
            throw "Set a non-placeholder value for $key in the ignored .env; no secret values were displayed."
        }
    }
    if ($values['CHIRYPTO_NATS_USER'] -ne 'chirypto_admin') {
        throw 'The local NATS operator username must remain chirypto_admin to match the checked-in NATS ACL configuration.'
    }

    $passwordKeys = @($required | Where-Object { $_ -match 'PASSWORD' })
    foreach ($key in $passwordKeys) {
        if ($values[$key] -notmatch '^[A-Za-z0-9_-]+$') {
            throw "$key must contain only URL-safe letters, digits, underscores, or hyphens; no secret values were displayed."
        }
    }
    $natsPasswords = @(
        $values['CHIRYPTO_NATS_PASSWORD'],
        $values['CHIRYPTO_NATS_API_PASSWORD'],
        $values['CHIRYPTO_NATS_MARKETDATA_PASSWORD'],
        $values['CHIRYPTO_NATS_REALTIME_PASSWORD'],
        $values['CHIRYPTO_NATS_ALERTWORKER_PASSWORD']
    )
    if (($natsPasswords | Select-Object -Unique).Count -ne $natsPasswords.Count) {
        throw 'Use distinct NATS passwords for the operator and each service identity; secret values were not displayed.'
    }
    return $values
}

foreach ($requiredCommand in @('docker', 'kind', 'kubectl', 'helm', 'go')) {
    if (-not (Get-Command $requiredCommand -ErrorAction SilentlyContinue)) {
        throw "Required command not found: $requiredCommand. Install it using the upstream instructions linked in docs/08-kubernetes-and-infrastructure.md."
    }
}
$EnvironmentValues = Assert-LocalEnvironment
foreach ($AdditionalValuesPath in $AdditionalValues) {
    if (-not (Test-Path -LiteralPath $AdditionalValuesPath -PathType Leaf)) {
        throw "Additional Helm values file not found: $AdditionalValuesPath"
    }
}

$images = @(
    @{ Target = 'api'; Name = 'chirypto/api:phase17-local' },
    @{ Target = 'marketdata'; Name = 'chirypto/marketdata:phase17-local' },
    @{ Target = 'realtime'; Name = 'chirypto/realtime:phase17-local' },
    @{ Target = 'alertworker'; Name = 'chirypto/alertworker:phase17-local' },
    @{ Target = 'migrator'; Name = 'chirypto/migrator:phase17-local' },
    @{ Target = 'nats-bootstrap'; Name = 'chirypto/nats-bootstrap:phase17-local' }
)
if (-not $SkipImageBuild) {
    foreach ($image in $images) {
        Invoke-Checked 'docker' @('build', '--file', (Join-Path $ProjectRoot 'Dockerfile'), '--target', $image.Target, '--tag', $image.Name, $ProjectRoot)
    }
}

$clusters = @(& kind get clusters)
if ($LASTEXITCODE -ne 0) {
    throw 'Could not list kind clusters.'
}
$clusterExists = $clusters -contains $ClusterName
if (-not $clusterExists) {
    Invoke-Checked 'kind' @('create', 'cluster', '--name', $ClusterName, '--config', $ClusterConfig, '--wait', '5m')
}
else {
    $kindnetDaemonSet = & kubectl --context $Context --namespace kube-system get daemonset kindnet --ignore-not-found --output=name
    if ($LASTEXITCODE -ne 0) {
        throw 'Could not inspect the existing cluster CNI.'
    }
    if (-not [string]::IsNullOrWhiteSpace(($kindnetDaemonSet -join ''))) {
        throw 'This existing kind cluster uses the default CNI; run task k8s:delete to recreate it with the Phase 18 Cilium configuration.'
    }
}

Invoke-Checked 'helm' @('repo', 'add', 'cilium', 'https://helm.cilium.io/', '--force-update')
Invoke-Checked 'helm' @('repo', 'update', 'cilium')
Invoke-Checked 'helm' @(
    'upgrade', '--install', 'cilium', 'cilium/cilium',
    '--version', '1.20.5',
    '--kube-context', $Context,
    '--namespace', 'kube-system',
    '--set', 'operator.replicas=1',
    '--set', 'kubeProxyReplacement=true',
    '--set', "k8sServiceHost=${ClusterName}-control-plane",
    '--set', 'k8sServicePort=6443',
    '--set', 'ipam.mode=kubernetes',
    '--wait', '--timeout', '10m'
)
Invoke-Checked 'kubectl' @('--context', $Context, 'wait', '--for=condition=Established', 'crd/ciliumnetworkpolicies.cilium.io', '--timeout=2m')
Invoke-Checked 'kubectl' @('--context', $Context, '--namespace', 'kube-system', 'rollout', 'status', 'daemonset/cilium', '--timeout=5m')

if (-not $SkipLocalImageLoad) {
    foreach ($image in $images) {
        Invoke-Checked 'kind' @('load', 'docker-image', $image.Name, '--name', $ClusterName)
    }
}

foreach ($namespace in @($AppNamespace, $DataNamespace)) {
    $namespaceManifest = & kubectl --context $Context create namespace $namespace --dry-run=client -o yaml
    if ($LASTEXITCODE -ne 0) {
        throw "Could not prepare namespace $namespace."
    }
    $namespaceManifest | & kubectl --context $Context apply -f -
    if ($LASTEXITCODE -ne 0) {
        throw "Could not apply namespace $namespace."
    }
    Invoke-Checked 'kubectl' @(
        '--context', $Context, 'label', 'namespace', $namespace,
        'pod-security.kubernetes.io/enforce=restricted',
        'pod-security.kubernetes.io/enforce-version=latest',
        'pod-security.kubernetes.io/audit=restricted',
        'pod-security.kubernetes.io/audit-version=latest',
        'pod-security.kubernetes.io/warn=restricted',
        'pod-security.kubernetes.io/warn-version=latest',
        '--overwrite'
    )
}

$localAuthSecretKeys = @(
    'CHIRYPTO_AUTH_JWT_ACTIVE_KEY_ID',
    'CHIRYPTO_AUTH_JWT_SIGNING_KEY',
    'CHIRYPTO_AUTH_JWT_PUBLIC_KEYS',
    'CHIRYPTO_AUTH_REFRESH_DERIVATION_ACTIVE_KEY_ID',
    'CHIRYPTO_AUTH_REFRESH_DERIVATION_KEYS',
    'CHIRYPTO_K8S_SMOKE_PASSWORD'
)
$localAuthValues = @{}
$existingSecretJson = & kubectl --context $Context --namespace $AppNamespace get secret chirypto-runtime --ignore-not-found --output=json
if ($LASTEXITCODE -ne 0) {
    throw 'Could not inspect the existing local runtime Secret.'
}
if (-not [string]::IsNullOrWhiteSpace(($existingSecretJson -join ''))) {
    try {
        $existingSecret = ($existingSecretJson -join "`n") | ConvertFrom-Json
        foreach ($key in $localAuthSecretKeys) {
            $encodedValue = $existingSecret.data.PSObject.Properties[$key]
            if ($null -eq $encodedValue -or [string]::IsNullOrWhiteSpace([string]$encodedValue.Value)) {
                $localAuthValues = @{}
                break
            }
            $localAuthValues[$key] = [Text.Encoding]::UTF8.GetString([Convert]::FromBase64String([string]$encodedValue.Value))
        }
    }
    catch {
        $localAuthValues = @{}
    }
}
if ($localAuthValues.Count -ne $localAuthSecretKeys.Count) {
    Push-Location $ProjectRoot
    try {
        $generatedCredentialsJson = & go run './cmd/k8slocalauth'
        if ($LASTEXITCODE -ne 0) {
            throw 'Could not generate local authentication credentials.'
        }
    }
    finally {
        Pop-Location
    }
    try {
        $generatedCredentials = ($generatedCredentialsJson -join "`n") | ConvertFrom-Json
        foreach ($key in $localAuthSecretKeys) {
            $generatedValue = $generatedCredentials.PSObject.Properties[$key]
            if ($null -eq $generatedValue -or [string]::IsNullOrWhiteSpace([string]$generatedValue.Value)) {
                throw 'Generated local authentication credentials were incomplete.'
            }
            $localAuthValues[$key] = [string]$generatedValue.Value
        }
    }
    catch {
        throw 'Could not prepare local authentication credentials; secret values were not displayed.'
    }
}

foreach ($namespace in @($AppNamespace, $DataNamespace)) {
    $secretKeys = @(
        'CHIRYPTO_POSTGRES_ADMIN_PASSWORD',
        'CHIRYPTO_APP_DB_PASSWORD',
        'CHIRYPTO_MARKET_DB_PASSWORD',
        'CHIRYPTO_ALERT_DB_PASSWORD',
        'CHIRYPTO_REDIS_PASSWORD',
        'CHIRYPTO_NATS_PASSWORD',
        'CHIRYPTO_NATS_API_PASSWORD',
        'CHIRYPTO_NATS_MARKETDATA_PASSWORD',
        'CHIRYPTO_NATS_REALTIME_PASSWORD',
        'CHIRYPTO_NATS_ALERTWORKER_PASSWORD'
    )
    $secretData = @{}
    foreach ($key in $secretKeys) {
        $secretData[$key] = [Convert]::ToBase64String([Text.Encoding]::UTF8.GetBytes($EnvironmentValues[$key]))
    }
    if ($namespace -eq $AppNamespace) {
        foreach ($key in $localAuthSecretKeys) {
            $secretData[$key] = [Convert]::ToBase64String([Text.Encoding]::UTF8.GetBytes($localAuthValues[$key]))
        }
    }
    $secretObject = @{
        apiVersion = 'v1'
        kind = 'Secret'
        metadata = @{ name = 'chirypto-runtime'; namespace = $namespace }
        type = 'Opaque'
        data = $secretData
    }
    $secretManifest = $secretObject | ConvertTo-Json -Depth 10 -Compress
    $secretManifest | & kubectl --context $Context apply -f -
    if ($LASTEXITCODE -ne 0) {
        throw "Could not apply the runtime Secret in $namespace."
    }
}

Invoke-Checked 'helm' @('upgrade', '--install', 'traefik', $TraefikChart, '--repo', $TraefikRepository, '--version', '43.4.0', '--kube-context', $Context, '--namespace', 'traefik', '--create-namespace', '--values', $TraefikValuesPath, '--wait', '--timeout', '10m')
Invoke-Checked 'kubectl' @('--context', $Context, '--namespace', 'traefik', 'rollout', 'status', 'deployment/traefik', '--timeout=5m')

$certificateDirectory = Join-Path ([System.IO.Path]::GetTempPath()) ("chirypto-kind-tls-" + [guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Path $certificateDirectory | Out-Null
try {
    $certificatePath = Join-Path $certificateDirectory 'tls.crt'
    $keyPath = Join-Path $certificateDirectory 'tls.key'
    Push-Location $ProjectRoot
    try {
        Invoke-Checked 'go' @('run', './cmd/k8slocalcert', '-cert', $certificatePath, '-key', $keyPath)
    }
    finally {
        Pop-Location
    }
    $tlsManifest = & kubectl --context $Context --namespace $AppNamespace create secret tls chirypto-local-tls --cert=$certificatePath --key=$keyPath --dry-run=client --output=yaml
    if ($LASTEXITCODE -ne 0) {
        throw 'Could not prepare the local TLS Secret.'
    }
    $tlsManifest | & kubectl --context $Context --namespace $AppNamespace apply -f -
    if ($LASTEXITCODE -ne 0) {
        throw 'Could not apply the local TLS Secret.'
    }
}
finally {
    Remove-Item -LiteralPath $certificateDirectory -Recurse -Force
}

$helmBaseArguments = @(
    'upgrade', '--install', $ReleaseName, $ChartPath,
    '--kube-context', $Context,
    '--namespace', $AppNamespace,
    '--create-namespace',
    '--values', $ValuesPath,
    '--wait', '--wait-for-jobs', '--timeout', '10m'
)
foreach ($AdditionalValuesPath in $AdditionalValues) {
    $helmBaseArguments += @('--values', $AdditionalValuesPath)
}
Invoke-Checked 'helm' ($helmBaseArguments + @('--set', 'backend.enabled=false', '--set', 'migrations.enabled=false'))
Invoke-Checked 'helm' ($helmBaseArguments + @('--set', 'backend.enabled=false', '--set', 'migrations.enabled=true'))
Invoke-Checked 'helm' ($helmBaseArguments + @('--set', 'backend.enabled=true', '--set', 'migrations.enabled=false'))

& (Join-Path $PSScriptRoot 'k8s-smoke.ps1') -Context $Context
& (Join-Path $PSScriptRoot 'k8s-security-test.ps1') -Context $Context