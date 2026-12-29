param(
    [string]$Context = 'kind-chirypto'
)

$ErrorActionPreference = 'Stop'
$namespace = 'chirypto-app'
$dataNamespace = 'chirypto-data'
$releaseName = 'chirypto'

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

function Wait-ForNamespaceJobs {
    param([Parameter(Mandatory = $true)][string]$Namespace)
    $jobs = & kubectl '--context' $Context '--namespace' $Namespace 'get' 'jobs' '--output=name'
    if ($LASTEXITCODE -ne 0) {
        throw "Could not inspect jobs in namespace $Namespace."
    }
    foreach ($job in $jobs) {
        if (-not [string]::IsNullOrWhiteSpace($job)) {
            Invoke-Checked 'kubectl' @('--context', $Context, '--namespace', $Namespace, 'wait', '--for=condition=complete', $job, '--timeout=5m')
        }
    }
}

$historyJson = & helm '--kube-context' $Context '--namespace' $namespace 'history' $releaseName '--output' 'json'
if ($LASTEXITCODE -ne 0) {
    throw 'Could not read the deployed Helm release history.'
}
$history = ($historyJson -join "`n") | ConvertFrom-Json
$deployedRevision = $history | Where-Object { $_.status -eq 'deployed' } | Sort-Object { [int]$_.revision } -Descending | Select-Object -First 1
if ($null -eq $deployedRevision) {
    throw 'The Helm release has no deployed revision to restore.'
}
$startingRevision = [int]$deployedRevision.revision

Wait-ForNamespaceJobs -Namespace $namespace
Wait-ForNamespaceJobs -Namespace $dataNamespace

$restoreRequired = $false
try {
    $restoreRequired = $true
    Invoke-Checked 'helm' @(
        '--kube-context', $Context,
        '--namespace', $namespace,
        'upgrade', '--install', $releaseName,
        (Join-Path (Split-Path -Parent $PSScriptRoot) 'deploy\helm\chirypto'),
        '--reuse-values',
        '--set-string', 'app.environment=test',
        '--set', 'migrations.enabled=false',
        '--wait', '--timeout', '5m'
    )
    Wait-ForNamespaceJobs -Namespace $namespace
    Wait-ForNamespaceJobs -Namespace $dataNamespace
    & (Join-Path $PSScriptRoot 'k8s-smoke.ps1') -Context $Context

    Invoke-Checked 'helm' @(
        '--kube-context', $Context,
        '--namespace', $namespace,
        'rollback', $releaseName, "$startingRevision",
        '--wait', '--timeout', '5m'
    )
    $restoreRequired = $false
    Wait-ForNamespaceJobs -Namespace $namespace
    Wait-ForNamespaceJobs -Namespace $dataNamespace
    & (Join-Path $PSScriptRoot 'k8s-smoke.ps1') -Context $Context
}
finally {
    if ($restoreRequired) {
        Invoke-Checked 'helm' @(
            '--kube-context', $Context,
            '--namespace', $namespace,
            'rollback', $releaseName, "$startingRevision",
            '--wait', '--timeout', '5m'
        )
        Wait-ForNamespaceJobs -Namespace $namespace
        Wait-ForNamespaceJobs -Namespace $dataNamespace
        & (Join-Path $PSScriptRoot 'k8s-smoke.ps1') -Context $Context
    }
}

Write-Output 'Digest-pinned release upgrade, authenticated smoke checks, Helm revision rollback, and post-rollback smoke checks passed.'