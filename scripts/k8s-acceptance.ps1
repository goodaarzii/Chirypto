param(
    [string]$Context = 'kind-chirypto'
)

$ErrorActionPreference = 'Stop'
$image = 'chirypto/api:phase17-local'
$rolloutImage = 'chirypto/api:phase17-rollout'
$namespace = 'chirypto-app'
$deployment = 'chirypto-api'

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

Invoke-Checked 'kubectl' @('--context', $Context, '--namespace', $namespace, 'delete', 'pod', '-l', 'app.kubernetes.io/component=api', '--wait=false')
Invoke-Checked 'kubectl' @('--context', $Context, '--namespace', $namespace, 'rollout', 'status', "deployment/$deployment", '--timeout=5m')
& (Join-Path $PSScriptRoot 'k8s-smoke.ps1') -Context $Context

Invoke-Checked 'docker' @('image', 'tag', $image, $rolloutImage)
Invoke-Checked 'kind' @('load', 'docker-image', $rolloutImage, '--name', ($Context -replace '^kind-', ''))
try {
    Invoke-Checked 'kubectl' @('--context', $Context, '--namespace', $namespace, 'set', 'image', "deployment/$deployment", "api=$rolloutImage")
    Invoke-Checked 'kubectl' @('--context', $Context, '--namespace', $namespace, 'rollout', 'status', "deployment/$deployment", '--timeout=5m')
    & (Join-Path $PSScriptRoot 'k8s-smoke.ps1') -Context $Context
}
finally {
    Invoke-Checked 'kubectl' @('--context', $Context, '--namespace', $namespace, 'set', 'image', "deployment/$deployment", "api=$image")
    Invoke-Checked 'kubectl' @('--context', $Context, '--namespace', $namespace, 'rollout', 'status', "deployment/$deployment", '--timeout=5m')
}

Write-Output 'API pod recovery and a local image-tag rolling update passed; the chart image was restored.'