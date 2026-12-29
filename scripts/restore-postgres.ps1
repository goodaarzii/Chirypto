[CmdletBinding()]
param(
    [Parameter(Mandatory = $true)]
    [string]$BackupDirectory,

    [Parameter(Mandatory = $true)]
    [ValidateSet('app_db', 'market_db', 'alert_db')]
    [string]$Database,

    [Parameter(Mandatory = $true)]
    [ValidatePattern('^[a-z][a-z0-9_]{0,62}$')]
    [string]$TargetDatabase,

    [string]$PostgresContainerName
)

$ErrorActionPreference = 'Stop'

function Invoke-PostgresContainerScript {
    param(
        [Parameter(Mandatory = $true)]
        [string]$Stage,

        [Parameter(Mandatory = $true)]
        [string]$Command,

        [switch]$RunAsRoot,

        [switch]$CaptureOutput
    )

    if ($PostgresContainerName) {
        if ($RunAsRoot) {
            if ($CaptureOutput) {
                $output = & docker exec --user root $PostgresContainerName sh -ec $Command
            }
            else {
                & docker exec --user root $PostgresContainerName sh -ec $Command
            }
        }
        elseif ($CaptureOutput) {
            $output = & docker exec $PostgresContainerName sh -ec $Command
        }
        else {
            & docker exec $PostgresContainerName sh -ec $Command
        }
    }
    elseif ($RunAsRoot) {
        if ($CaptureOutput) {
            $output = & docker compose exec -T --user root postgres sh -ec $Command
        }
        else {
            & docker compose exec -T --user root postgres sh -ec $Command
        }
    }
    elseif ($CaptureOutput) {
        $output = & docker compose exec -T postgres sh -ec $Command
    }
    else {
        & docker compose exec -T postgres sh -ec $Command
    }
    if ($LASTEXITCODE -ne 0) {
        throw "Local PostgreSQL restore failed during $Stage (exit code $LASTEXITCODE)."
    }
    if ($CaptureOutput) {
        return $output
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
        throw 'Unable to copy the backup into the local PostgreSQL container.'
    }
}

$repositoryRoot = [System.IO.Path]::GetFullPath((Join-Path $PSScriptRoot '..'))
$backupRoot = [System.IO.Path]::GetFullPath((Join-Path $repositoryRoot 'backups')).TrimEnd([System.IO.Path]::DirectorySeparatorChar) + [System.IO.Path]::DirectorySeparatorChar
$backupDirectoryFull = [System.IO.Path]::GetFullPath($BackupDirectory)
if (-not $backupDirectoryFull.StartsWith($backupRoot, [System.StringComparison]::OrdinalIgnoreCase)) {
    throw 'BackupDirectory must point to a generated directory under the ignored repository backups folder.'
}

$targetPrefix = $Database + '_restore_'
if (-not $TargetDatabase.StartsWith($targetPrefix, [System.StringComparison]::Ordinal)) {
    throw "TargetDatabase must be a new name beginning with '$targetPrefix'; service database names cannot be restore targets."
}

$manifestPath = Join-Path $backupDirectoryFull 'manifest.json'
if (-not (Test-Path -LiteralPath $manifestPath -PathType Leaf)) {
    throw 'Backup manifest is missing; no restore was started.'
}
$manifest = Get-Content -LiteralPath $manifestPath -Raw | ConvertFrom-Json
if ($manifest.formatVersion -ne 1 -or $manifest.dumpFormat -ne 'pg_dump custom') {
    throw 'Backup manifest format is unsupported; no restore was started.'
}
$matchingEntries = @($manifest.databases | Where-Object { $_.database -eq $Database })
if ($matchingEntries.Count -ne 1) {
    throw "Backup manifest does not contain exactly one '$Database' dump."
}
$entry = $matchingEntries[0]
if ([System.IO.Path]::GetFileName([string]$entry.file) -ne [string]$entry.file -or [string]$entry.file -ne "$Database.dump") {
    throw 'Backup manifest contains an invalid dump filename.'
}
$backupFile = Join-Path $backupDirectoryFull ([string]$entry.file)
if (-not (Test-Path -LiteralPath $backupFile -PathType Leaf)) {
    throw 'The selected database dump is missing; no restore was started.'
}
$actualHash = (Get-FileHash -LiteralPath $backupFile -Algorithm SHA256).Hash.ToLowerInvariant()
if ($actualHash -ne ([string]$entry.sha256).ToLowerInvariant()) {
    throw 'The selected database dump does not match the manifest checksum; no restore was started.'
}

$databaseSpecs = @{
    app_db = @{ Role = 'chirypto_app'; PasswordVariable = 'CHIRYPTO_APP_DB_PASSWORD' }
    market_db = @{ Role = 'chirypto_market'; PasswordVariable = 'CHIRYPTO_MARKET_DB_PASSWORD' }
    alert_db = @{ Role = 'chirypto_alert'; PasswordVariable = 'CHIRYPTO_ALERT_DB_PASSWORD' }
}
$spec = $databaseSpecs[$Database]
$runId = [Guid]::NewGuid().ToString('N')
$containerDumpPath = "/tmp/chirypto-restore-$runId.dump"
$temporaryPathCreated = $false
$targetCreated = $false

try {
    Copy-ToPostgresContainer -HostPath $backupFile -ContainerPath $containerDumpPath
    $temporaryPathCreated = $true

    $prepareCommand = 'set -eu; chown postgres:postgres ' + $containerDumpPath + '; chmod 600 ' + $containerDumpPath + '; pg_restore --list ' + $containerDumpPath + ' >/dev/null'
    Invoke-PostgresContainerScript -Stage 'dump archive validation' -Command $prepareCommand -RunAsRoot

    $targetQuery = "SELECT 1 FROM pg_database WHERE datname = '$TargetDatabase'"
    $checkTargetCommand = 'set -eu; PGPASSWORD="$CHIRYPTO_POSTGRES_ADMIN_PASSWORD" psql --host=127.0.0.1 --username=chirypto_admin --dbname=postgres --tuples-only --no-align --command="' + $targetQuery + '"'
    $targetExists = Invoke-PostgresContainerScript -Stage 'restore target check' -Command $checkTargetCommand -CaptureOutput
    if (($targetExists | Out-String).Trim() -eq '1') {
        throw "Restore target '$TargetDatabase' already exists; it was not modified. Choose a new target name."
    }

    $createTargetCommand = 'set -eu; PGPASSWORD="$CHIRYPTO_POSTGRES_ADMIN_PASSWORD" createdb --host=127.0.0.1 --username=chirypto_admin --owner=' + $spec.Role + ' ' + $TargetDatabase
    Invoke-PostgresContainerScript -Stage "create target '$TargetDatabase'" -Command $createTargetCommand
    $targetCreated = $true

    $restoreCommand = 'set -eu; PGPASSWORD="$' + $spec.PasswordVariable + '" pg_restore --host=127.0.0.1 --username=' + $spec.Role + ' --dbname=' + $TargetDatabase + ' --no-owner --no-acl --exit-on-error ' + $containerDumpPath
    Invoke-PostgresContainerScript -Stage "restore into '$TargetDatabase'" -Command $restoreCommand

    $verifyCommand = 'set -eu; PGPASSWORD="$' + $spec.PasswordVariable + '" psql --host=127.0.0.1 --username=' + $spec.Role + ' --dbname=' + $TargetDatabase + ' --tuples-only --no-align --command="SELECT 1"'
    Invoke-PostgresContainerScript -Stage "verify target '$TargetDatabase'" -Command $verifyCommand | Out-Null

    Write-Output "Restored '$Database' into new local database '$TargetDatabase'. The original service database was not modified; review the target before any separate cutover decision."
}
catch {
    if ($targetCreated) {
        Write-Warning "The new target '$TargetDatabase' may be partial. It was not automatically dropped; inspect it before any cleanup."
    }
    throw
}
finally {
    if ($temporaryPathCreated) {
        try {
            Invoke-PostgresContainerScript -Stage 'temporary restore file cleanup' -Command ('rm -f ' + $containerDumpPath) -RunAsRoot | Out-Null
        }
        catch {
        }
    }
}