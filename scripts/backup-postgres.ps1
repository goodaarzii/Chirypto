[CmdletBinding()]
param(
    [string]$PostgresContainerName
)

$ErrorActionPreference = 'Stop'

function Invoke-PostgresContainerScript {
    param(
        [Parameter(Mandatory = $true)]
        [string]$Stage,

        [Parameter(Mandatory = $true)]
        [string]$Command,

        [switch]$RunAsRoot
    )

    if ($PostgresContainerName) {
        if ($RunAsRoot) {
            & docker exec --user root $PostgresContainerName sh -ec $Command
        }
        else {
            & docker exec $PostgresContainerName sh -ec $Command
        }
    }
    elseif ($RunAsRoot) {
        & docker compose exec -T --user root postgres sh -ec $Command
    }
    else {
        & docker compose exec -T postgres sh -ec $Command
    }
    if ($LASTEXITCODE -ne 0) {
        throw "Local PostgreSQL backup failed during $Stage (exit code $LASTEXITCODE)."
    }
}

function Copy-FromPostgresContainer {
    param(
        [Parameter(Mandatory = $true)]
        [string]$ContainerPath,

        [Parameter(Mandatory = $true)]
        [string]$HostPath
    )

    if ($PostgresContainerName) {
        & docker cp "${PostgresContainerName}:$ContainerPath" $HostPath
    }
    else {
        & docker compose cp "postgres:$ContainerPath" $HostPath
    }
    if ($LASTEXITCODE -ne 0) {
        throw 'Unable to copy the PostgreSQL dump between the container and protected local directory.'
    }
}

function Copy-ToPostgresContainer {
    param(
        [Parameter(Mandatory = $true)]
        [string]$HostPath,

        [Parameter(Mandatory = $true)]
        [string]$ContainerPath
    )

    if ($PostgresContainerName) {
        & docker cp $HostPath "${PostgresContainerName}:$ContainerPath"
    }
    else {
        & docker compose cp $HostPath "postgres:$ContainerPath"
    }
    if ($LASTEXITCODE -ne 0) {
        throw 'Unable to copy the PostgreSQL dump back into the container for validation.'
    }
}

$repositoryRoot = [System.IO.Path]::GetFullPath((Join-Path $PSScriptRoot '..'))
$backupRoot = Join-Path $repositoryRoot 'backups'
New-Item -ItemType Directory -Path $backupRoot -Force | Out-Null

$timestamp = [DateTime]::UtcNow.ToString('yyyyMMddTHHmmssZ')
$runId = [Guid]::NewGuid().ToString('N')
$backupDirectory = Join-Path $backupRoot "backup-$timestamp-$($runId.Substring(0, 8))"
New-Item -ItemType Directory -Path $backupDirectory | Out-Null

try {
    $directoryAcl = Get-Acl -LiteralPath $backupDirectory
    $directoryAcl.SetAccessRuleProtection($true, $false)
    $currentUser = [System.Security.Principal.WindowsIdentity]::GetCurrent().User
    $currentUserRule = [System.Security.AccessControl.FileSystemAccessRule]::new(
        $currentUser,
        [System.Security.AccessControl.FileSystemRights]::Modify,
        [System.Security.AccessControl.InheritanceFlags]::ContainerInherit -bor [System.Security.AccessControl.InheritanceFlags]::ObjectInherit,
        [System.Security.AccessControl.PropagationFlags]::None,
        [System.Security.AccessControl.AccessControlType]::Allow)
    $directoryAcl.SetAccessRule($currentUserRule)
    Set-Acl -LiteralPath $backupDirectory -AclObject $directoryAcl
}
catch {
    Remove-Item -LiteralPath $backupDirectory -Force -ErrorAction SilentlyContinue
    throw 'Unable to restrict access to the local backup directory; no database dump was started.'
}

$databaseSpecs = @(
    [PSCustomObject]@{ Database = 'app_db'; Role = 'chirypto_app'; PasswordVariable = 'CHIRYPTO_APP_DB_PASSWORD' }
    [PSCustomObject]@{ Database = 'market_db'; Role = 'chirypto_market'; PasswordVariable = 'CHIRYPTO_MARKET_DB_PASSWORD' }
    [PSCustomObject]@{ Database = 'alert_db'; Role = 'chirypto_alert'; PasswordVariable = 'CHIRYPTO_ALERT_DB_PASSWORD' }
)
$temporaryContainerPaths = [System.Collections.Generic.List[string]]::new()
$createdHostFiles = [System.Collections.Generic.List[string]]::new()
$backupEntries = @()
$backupComplete = $false

try {
    foreach ($spec in $databaseSpecs) {
        $containerDumpPath = "/tmp/chirypto-backup-$runId-$($spec.Database).dump"
        $verifyContainerPath = "/tmp/chirypto-verify-$runId-$($spec.Database).dump"
        $partialPath = Join-Path $backupDirectory "$($spec.Database).dump.partial"
        $finalPath = Join-Path $backupDirectory "$($spec.Database).dump"
        $temporaryContainerPaths.Add($containerDumpPath)
        $temporaryContainerPaths.Add($verifyContainerPath)

        $dumpCommand = 'set -eu; umask 077; PGPASSWORD="$' + $spec.PasswordVariable + '" pg_dump --host=127.0.0.1 --username=' + $spec.Role + ' --format=custom --no-owner --no-acl --file=' + $containerDumpPath + ' --dbname=' + $spec.Database
        Invoke-PostgresContainerScript -Stage "dump database $($spec.Database)" -Command $dumpCommand

        $createdHostFiles.Add($partialPath)
        Copy-FromPostgresContainer -ContainerPath $containerDumpPath -HostPath $partialPath

        Copy-ToPostgresContainer -HostPath $partialPath -ContainerPath $verifyContainerPath
        $validateCommand = 'set -eu; pg_restore --list ' + $verifyContainerPath + ' >/dev/null'
        Invoke-PostgresContainerScript -Stage "validate copied archive for $($spec.Database)" -Command $validateCommand -RunAsRoot

        Move-Item -LiteralPath $partialPath -Destination $finalPath
        $createdHostFiles.Add($finalPath)
        $hash = (Get-FileHash -LiteralPath $finalPath -Algorithm SHA256).Hash.ToLowerInvariant()
        $fileInfo = Get-Item -LiteralPath $finalPath
        $backupEntries += [PSCustomObject]@{
            database = $spec.Database
            file = [System.IO.Path]::GetFileName($finalPath)
            sha256 = $hash
            sizeBytes = $fileInfo.Length
        }
    }

    $manifestPath = Join-Path $backupDirectory 'manifest.json'
    $createdHostFiles.Add($manifestPath)
    $manifest = [ordered]@{
        formatVersion = 1
        dumpFormat = 'pg_dump custom'
        createdAtUtc = [DateTime]::UtcNow.ToString('o')
        databases = $backupEntries
    }
    $manifestJson = ConvertTo-Json -InputObject $manifest -Depth 5
    [System.IO.File]::WriteAllText($manifestPath, $manifestJson, [System.Text.UTF8Encoding]::new($false))
    $backupComplete = $true

    Write-Output "Created three local PostgreSQL backups in the ignored protected directory: $backupDirectory"
    Write-Output 'The dumps contain database data; keep them local and verify retention/access requirements before storing them elsewhere.'
}
catch {
    foreach ($path in $createdHostFiles) {
        Remove-Item -LiteralPath $path -Force -ErrorAction SilentlyContinue
    }
    Remove-Item -LiteralPath $backupDirectory -Force -ErrorAction SilentlyContinue
    throw
}
finally {
    if ($temporaryContainerPaths.Count -gt 0) {
        $cleanupCommand = 'rm -f ' + ($temporaryContainerPaths -join ' ')
        try {
            Invoke-PostgresContainerScript -Stage 'temporary dump cleanup' -Command $cleanupCommand -RunAsRoot | Out-Null
        }
        catch {
        }
    }
    if (-not $backupComplete) {
        Remove-Item -LiteralPath $backupDirectory -Force -ErrorAction SilentlyContinue
    }
}