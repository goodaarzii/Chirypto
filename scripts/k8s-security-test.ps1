param(
    [string]$Context = 'kind-chirypto'
)

$ErrorActionPreference = 'Stop'
$appNamespace = 'chirypto-app'
$dataNamespace = 'chirypto-data'
$untrustedNamespace = 'chirypto-untrusted-' + [guid]::NewGuid().ToString('N').Substring(0, 8)
$probeName = 'chirypto-egress-probe'
$collectorProbeName = 'chirypto-collector-egress-probe'
$probeImage = 'busybox:1.37.0'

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

function Assert-Denied {
    param(
        [Parameter(Mandatory = $true)][string]$Namespace,
        [Parameter(Mandatory = $true)][string]$Pod,
        [Parameter(Mandatory = $true)][string]$HostName,
        [Parameter(Mandatory = $true)][int]$Port,
        [Parameter(Mandatory = $true)][string]$Description
    )
    $previousErrorActionPreference = $ErrorActionPreference
    try {
        $ErrorActionPreference = 'Continue'
        $null = & kubectl --context $Context --namespace $Namespace exec $Pod -- nc -z -w 2 $HostName $Port 2>&1
        $probeExitCode = $LASTEXITCODE
    }
    finally {
        $ErrorActionPreference = $previousErrorActionPreference
    }
    if ($probeExitCode -eq 0) {
        throw "Unexpectedly permitted network path: $Description."
    }
    Write-Output "Confirmed denied: $Description."
}

function Assert-RestrictedPodSpec {
    param(
        [Parameter(Mandatory = $true)]$PodSpec,
        [Parameter(Mandatory = $true)][string]$Name
    )
    if ($PodSpec.automountServiceAccountToken -ne $false -or $PodSpec.securityContext.runAsNonRoot -ne $true) {
        throw "$Name does not disable service-account token mounts or require a non-root identity."
    }
    $containers = @()
    if ($null -ne $PodSpec.initContainers) {
        $containers += @($PodSpec.initContainers)
    }
    if ($null -ne $PodSpec.containers) {
        $containers += @($PodSpec.containers)
    }
    if ($containers.Count -eq 0) {
        throw "$Name does not define any containers."
    }
    foreach ($container in $containers) {
        if ($container.securityContext.allowPrivilegeEscalation -ne $false -or
            $container.securityContext.readOnlyRootFilesystem -ne $true -or
            @($container.securityContext.capabilities.drop) -notcontains 'ALL') {
            throw "$Name container $($container.name) is missing a Restricted security setting."
        }
    }
}

$networkPolicy = & kubectl --context $Context --namespace $appNamespace get networkpolicy chirypto-default-deny --output=name
if ($LASTEXITCODE -ne 0 -or [string]::IsNullOrWhiteSpace(($networkPolicy -join ''))) {
    throw 'The app namespace default-deny NetworkPolicy is missing.'
}
$ciliumPolicy = & kubectl --context $Context --namespace $appNamespace get ciliumnetworkpolicy chirypto-collector-provider-egress --output=name
if ($LASTEXITCODE -ne 0 -or [string]::IsNullOrWhiteSpace(($ciliumPolicy -join ''))) {
    throw 'The collector provider CiliumNetworkPolicy is missing.'
}

foreach ($namespace in @($appNamespace, $dataNamespace)) {
    $quotaName = if ($namespace -eq $appNamespace) { 'chirypto-app-quota' } else { 'chirypto-data-quota' }
    $limitRangeName = if ($namespace -eq $appNamespace) { 'chirypto-app-limits' } else { 'chirypto-data-limits' }
    Invoke-Checked 'kubectl' @('--context', $Context, '--namespace', $namespace, 'get', 'resourcequota', $quotaName, '--output=name')
    Invoke-Checked 'kubectl' @('--context', $Context, '--namespace', $namespace, 'get', 'limitrange', $limitRangeName, '--output=name')
}

$serviceAccounts = @(
    @{ Namespace = $appNamespace; Name = 'chirypto-api' },
    @{ Namespace = $appNamespace; Name = 'chirypto-market-query' },
    @{ Namespace = $appNamespace; Name = 'chirypto-collector' },
    @{ Namespace = $appNamespace; Name = 'chirypto-realtime' },
    @{ Namespace = $appNamespace; Name = 'chirypto-alertworker' },
    @{ Namespace = $appNamespace; Name = 'chirypto-migrate-app' },
    @{ Namespace = $appNamespace; Name = 'chirypto-migrate-market' },
    @{ Namespace = $appNamespace; Name = 'chirypto-migrate-alert' },
    @{ Namespace = $dataNamespace; Name = 'chirypto-postgres' },
    @{ Namespace = $dataNamespace; Name = 'chirypto-redis' },
    @{ Namespace = $dataNamespace; Name = 'chirypto-nats' },
    @{ Namespace = $dataNamespace; Name = 'chirypto-nats-bootstrap' }
)
foreach ($serviceAccount in $serviceAccounts) {
    $identity = "system:serviceaccount:$($serviceAccount.Namespace):$($serviceAccount.Name)"
    foreach ($permission in @(@('get', 'secrets'), @('list', 'secrets'), @('create', 'pods'))) {
        $authorization = & kubectl --context $Context auth can-i $permission[0] $permission[1] "--as=$identity" "--namespace=$($serviceAccount.Namespace)"
        $authorizationExitCode = $LASTEXITCODE
        if ($authorizationExitCode -gt 1 -or ($authorization -join '').Trim() -ne 'no') {
            throw "ServiceAccount $($serviceAccount.Namespace)/$($serviceAccount.Name) unexpectedly has $($permission[0]) access to $($permission[1])."
        }
    }
}
Write-Output 'Confirmed workload service accounts have no Secret read or Pod-create permissions.'

foreach ($resource in @(
    @{ Kind = 'deployments'; Namespace = $appNamespace },
    @{ Kind = 'statefulsets'; Namespace = $dataNamespace },
    @{ Kind = 'jobs'; Namespace = $appNamespace },
    @{ Kind = 'jobs'; Namespace = $dataNamespace }
)) {
    $json = & kubectl --context $Context --namespace $resource.Namespace get $resource.Kind --output=json
    if ($LASTEXITCODE -ne 0) {
        throw "Could not inspect $($resource.Kind) in $($resource.Namespace)."
    }
    $items = (($json -join "`n") | ConvertFrom-Json).items
    foreach ($item in $items) {
        Assert-RestrictedPodSpec -PodSpec $item.spec.template.spec -Name "$($resource.Namespace)/$($item.metadata.name)"
    }
}

$apiEndpoint = & kubectl --context $Context --namespace $appNamespace get endpoints chirypto-api --output='jsonpath={.subsets[0].addresses[0].ip}'
if ($LASTEXITCODE -ne 0 -or [string]::IsNullOrWhiteSpace(($apiEndpoint -join ''))) {
    throw 'The API Service has no ready endpoint; network-denial probes would not be meaningful.'
}
$postgresEndpoint = & kubectl --context $Context --namespace $dataNamespace get endpoints chirypto-postgres --output='jsonpath={.subsets[0].addresses[0].ip}'
if ($LASTEXITCODE -ne 0 -or [string]::IsNullOrWhiteSpace(($postgresEndpoint -join ''))) {
    throw 'The PostgreSQL Service has no ready endpoint; network-denial probes would not be meaningful.'
}

$namespaceAndProbeManifest = @"
apiVersion: v1
kind: Namespace
metadata:
  name: $untrustedNamespace
  labels:
    pod-security.kubernetes.io/enforce: restricted
    pod-security.kubernetes.io/enforce-version: latest
---
apiVersion: v1
kind: Pod
metadata:
  name: network-probe
  namespace: $untrustedNamespace
spec:
  automountServiceAccountToken: false
  securityContext:
    runAsNonRoot: true
    runAsUser: 65532
    runAsGroup: 65532
    seccompProfile:
      type: RuntimeDefault
  containers:
    - name: probe
      image: $probeImage
      imagePullPolicy: IfNotPresent
      command: ["sh", "-ec", "sleep 600"]
      securityContext:
        allowPrivilegeEscalation: false
        readOnlyRootFilesystem: true
        capabilities:
          drop: ["ALL"]
"@
$namespaceAndProbeManifest | & kubectl --context $Context apply --filename=-
if ($LASTEXITCODE -ne 0) {
    & kubectl --context $Context delete namespace $untrustedNamespace --ignore-not-found --wait=true --timeout=2m
    throw 'Could not create the isolated network probe namespace and pod.'
}

$appProbeManifest = @"
apiVersion: v1
kind: Pod
metadata:
  name: $probeName
  namespace: $appNamespace
  labels:
    app.kubernetes.io/component: policy-probe
spec:
  automountServiceAccountToken: false
  securityContext:
    runAsNonRoot: true
    runAsUser: 65532
    runAsGroup: 65532
    seccompProfile:
      type: RuntimeDefault
  containers:
    - name: probe
      image: $probeImage
      imagePullPolicy: IfNotPresent
      command: ["sh", "-ec", "sleep 600"]
      securityContext:
        allowPrivilegeEscalation: false
        readOnlyRootFilesystem: true
        capabilities:
          drop: ["ALL"]
---
apiVersion: v1
kind: Pod
metadata:
  name: $collectorProbeName
  namespace: $appNamespace
  labels:
    app.kubernetes.io/component: collector
spec:
  automountServiceAccountToken: false
  securityContext:
    runAsNonRoot: true
    runAsUser: 65532
    runAsGroup: 65532
    seccompProfile:
      type: RuntimeDefault
  containers:
    - name: probe
      image: $probeImage
      imagePullPolicy: IfNotPresent
      command: ["sh", "-ec", "sleep 600"]
      securityContext:
        allowPrivilegeEscalation: false
        readOnlyRootFilesystem: true
        capabilities:
          drop: ["ALL"]
"@

try {
    $appProbeManifest | & kubectl --context $Context apply --filename=-
    if ($LASTEXITCODE -ne 0) {
        throw 'Could not create the app namespace egress probe.'
    }
    Invoke-Checked 'kubectl' @('--context', $Context, '--namespace', $untrustedNamespace, 'wait', '--for=condition=Ready', 'pod/network-probe', '--timeout=2m')
    Invoke-Checked 'kubectl' @('--context', $Context, '--namespace', $appNamespace, 'wait', '--for=condition=Ready', "pod/$probeName", '--timeout=2m')
    Invoke-Checked 'kubectl' @('--context', $Context, '--namespace', $appNamespace, 'wait', '--for=condition=Ready', "pod/$collectorProbeName", '--timeout=2m')

    Assert-Denied -Namespace $untrustedNamespace -Pod 'network-probe' -HostName 'chirypto-api.chirypto-app.svc.cluster.local' -Port 8080 -Description 'untrusted namespace to API'
    Assert-Denied -Namespace $untrustedNamespace -Pod 'network-probe' -HostName 'chirypto-postgres.chirypto-data.svc.cluster.local' -Port 5432 -Description 'untrusted namespace to PostgreSQL'

    Invoke-Checked 'kubectl' @('--context', $Context, '--namespace', $appNamespace, 'exec', $probeName, '--', 'nslookup', 'api.coinlore.net')
    Assert-Denied -Namespace $appNamespace -Pod $probeName -HostName 'api.coinlore.net' -Port 443 -Description 'non-collector workload to external market provider'
    Invoke-Checked 'kubectl' @('--context', $Context, '--namespace', $appNamespace, 'exec', $collectorProbeName, '--', 'nslookup', 'api.coinlore.net')
    Invoke-Checked 'kubectl' @('--context', $Context, '--namespace', $appNamespace, 'exec', $collectorProbeName, '--', 'nc', '-z', '-w', '5', 'api.coinlore.net', '443')
    Write-Output 'Confirmed the collector identity can reach the approved provider over HTTPS.'
    Invoke-Checked 'kubectl' @('--context', $Context, '--namespace', $appNamespace, 'exec', $collectorProbeName, '--', 'nslookup', 'example.com')
    Assert-Denied -Namespace $appNamespace -Pod $collectorProbeName -HostName 'example.com' -Port 443 -Description 'collector workload to an unapproved external host'

    $privilegedManifest = @"
apiVersion: v1
kind: Pod
metadata:
  name: restricted-privilege-probe
  namespace: $appNamespace
spec:
  containers:
    - name: probe
      image: $probeImage
      command: ["sh", "-ec", "sleep 1"]
      securityContext:
        privileged: true
"@
    $previousErrorActionPreference = $ErrorActionPreference
    try {
        $ErrorActionPreference = 'Continue'
        $null = $privilegedManifest | & kubectl --context $Context apply --dry-run=server --filename=- 2>&1
        $privilegedExitCode = $LASTEXITCODE
    }
    finally {
        $ErrorActionPreference = $previousErrorActionPreference
    }
    if ($privilegedExitCode -eq 0) {
        throw 'Restricted Pod Security Admission unexpectedly accepted a privileged pod.'
    }
    Write-Output 'Confirmed Pod Security Admission rejects a privileged pod.'
}
finally {
    & kubectl --context $Context --namespace $appNamespace delete pod $probeName --ignore-not-found --wait=true --timeout=1m
    & kubectl --context $Context --namespace $appNamespace delete pod $collectorProbeName --ignore-not-found --wait=true --timeout=1m
    & kubectl --context $Context delete namespace $untrustedNamespace --ignore-not-found --wait=true --timeout=2m
}

Write-Output 'Phase 18 Kubernetes security checks passed.'