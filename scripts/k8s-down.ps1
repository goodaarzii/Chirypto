param(
    [string]$Context = 'kind-chirypto',
    [switch]$DeleteCluster
)

$ErrorActionPreference = 'Stop'

if (Get-Command helm -ErrorAction SilentlyContinue) {
    & helm uninstall chirypto --kube-context $Context --namespace chirypto-app --wait
    if ($LASTEXITCODE -ne 0) {
        throw "helm uninstall failed with exit code $LASTEXITCODE"
    }
    & helm uninstall traefik --kube-context $Context --namespace traefik --wait
    if ($LASTEXITCODE -ne 0) {
        throw "helm uninstall traefik failed with exit code $LASTEXITCODE"
    }
}

if ($DeleteCluster) {
    if (-not (Get-Command kind -ErrorAction SilentlyContinue)) {
        throw 'kind is required to delete the local cluster.'
    }
    $clusterName = $Context -replace '^kind-', ''
    & kind delete cluster --name $clusterName
    if ($LASTEXITCODE -ne 0) {
        throw "kind delete cluster failed with exit code $LASTEXITCODE"
    }
}

Write-Output 'Helm release removed. Persistent volume claims remain unless the local kind cluster is deleted.'