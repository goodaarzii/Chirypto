param(
    [string]$Context = 'kind-chirypto'
)

$ErrorActionPreference = 'Stop'
$namespace = 'chirypto-app'
$releaseName = 'chirypto'
$chartPath = Join-Path (Split-Path -Parent $PSScriptRoot) 'deploy\helm\chirypto'
$images = @('api', 'marketdata', 'realtime', 'alertworker', 'migrator', 'nats-bootstrap')
$localTag = 'phase17-local'
$rolloutTag = 'phase19-rollback-' + [Guid]::NewGuid().ToString('N').Substring(0, 8)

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
    throw 'Could not read the current Helm release history.'
}
$history = ($historyJson -join "`n") | ConvertFrom-Json
$deployedRevision = $history | Where-Object { $_.status -eq 'deployed' } | Sort-Object { [int]$_.revision } -Descending | Select-Object -First 1
if ($null -eq $deployedRevision) {
    throw 'The local Helm release has no deployed revision to restore.'
}
$startingRevision = [int]$deployedRevision.revision

Wait-ForNamespaceJobs -Namespace $namespace
Wait-ForNamespaceJobs -Namespace 'chirypto-data'

$taggedImages = @()
$restoreRequired = $false
try {
    foreach ($image in $images) {
        $localImage = "chirypto/${image}:$localTag"
        $rolloutImage = "chirypto/${image}:$rolloutTag"
        Invoke-Checked 'docker' @('image', 'tag', $localImage, $rolloutImage)
        $taggedImages += $rolloutImage
        Invoke-Checked 'kind' @('load', 'docker-image', $rolloutImage, '--name', ($Context -replace '^kind-', ''))
    }

    $restoreRequired = $true
    Invoke-Checked 'helm' @(
        '--kube-context', $Context,
        '--namespace', $namespace,
        'upgrade', '--install', $releaseName, $chartPath,
        '--reuse-values',
        '--force-conflicts',
        '--set-string', "image.tag=$rolloutTag",
        '--set', 'migrations.enabled=false',
        '--set', 'natsBootstrap.enabled=false',
        '--wait', '--timeout', '5m'
    )
    & (Join-Path $PSScriptRoot 'k8s-smoke.ps1') -Context $Context

    Invoke-Checked 'helm' @(
        '--kube-context', $Context,
        '--namespace', $namespace,
        'rollback', $releaseName, "$startingRevision",
        '--wait', '--timeout', '5m'
    )
    $restoreRequired = $false
    Wait-ForNamespaceJobs -Namespace $namespace
    Wait-ForNamespaceJobs -Namespace 'chirypto-data'
    & (Join-Path $PSScriptRoot 'k8s-smoke.ps1') -Context $Context
}
finally {
    try {
        if ($restoreRequired) {
            Invoke-Checked 'helm' @(
                '--kube-context', $Context,
                '--namespace', $namespace,
                'rollback', $releaseName, "$startingRevision",
                '--wait', '--timeout', '5m'
            )
            Wait-ForNamespaceJobs -Namespace $namespace
            Wait-ForNamespaceJobs -Namespace 'chirypto-data'
            & (Join-Path $PSScriptRoot 'k8s-smoke.ps1') -Context $Context
        }
    }
    finally {
        foreach ($taggedImage in $taggedImages) {
            Invoke-Checked 'docker' @('image', 'rm', $taggedImage)
        }
    }
}

Write-Output 'Helm upgrade, authenticated smoke checks, revision rollback, and post-rollback smoke checks passed.'