$ErrorActionPreference = 'Stop'

$containerName = 'chirypto-pg-backup-restore-' + [Guid]::NewGuid().ToString('N')
$containerStarted = $false
$backupDirectory = $null
$repositoryRoot = [System.IO.Path]::GetFullPath((Join-Path $PSScriptRoot '..'))

function Invoke-TestDocker {
    param(
        [Parameter(Mandatory = $true)]
        [string]$Stage,

        [Parameter(Mandatory = $true)]
        [string[]]$Arguments,

        [switch]$CaptureOutput
    )

    if ($CaptureOutput) {
        $output = & docker @Arguments
    }
    else {
        & docker @Arguments | Out-Null
    }
    if ($LASTEXITCODE -ne 0) {
        throw "Isolated PostgreSQL backup/restore test failed during $Stage (exit code $LASTEXITCODE)."
    }
    if ($CaptureOutput) {
        return $output
    }
}

function Invoke-TestMigrations {
    param(
        [Parameter(Mandatory = $true)]
        [string]$Database,

        [Parameter(Mandatory = $true)]
        [string]$Role,

        [Parameter(Mandatory = $true)]
        [string]$MigrationDirectory,

        [Parameter(Mandatory = $true)]
        [int]$HostPort
    )

    $previousDriver = $env:GOOSE_DRIVER
    $previousConnection = $env:GOOSE_DBSTRING
    $env:GOOSE_DRIVER = 'postgres'
    $env:GOOSE_DBSTRING = "postgres://$Role@127.0.0.1:$HostPort/${Database}?sslmode=disable"
    Push-Location $repositoryRoot
    try {
        & go run ./cmd/dbmigrate "db/migrations/$MigrationDirectory"
        if ($LASTEXITCODE -ne 0) {
            throw "Isolated Goose migrations failed for '$Database' (exit code $LASTEXITCODE)."
        }
    }
    finally {
        if ($null -eq $previousDriver) {
            Remove-Item Env:GOOSE_DRIVER -ErrorAction SilentlyContinue
        }
        else {
            $env:GOOSE_DRIVER = $previousDriver
        }
        if ($null -eq $previousConnection) {
            Remove-Item Env:GOOSE_DBSTRING -ErrorAction SilentlyContinue
        }
        else {
            $env:GOOSE_DBSTRING = $previousConnection
        }
        Pop-Location
    }
}

try {
    $containerOutput = Invoke-TestDocker -Stage 'temporary container startup' -CaptureOutput -Arguments @(
        'run', '--detach', '--rm', '--name', $containerName,
        '--publish', '127.0.0.1::5432',
        '--tmpfs', '/var/lib/postgresql:rw,noexec,nosuid,size=128m',
        '--env', 'POSTGRES_USER=postgres',
        '--env', 'POSTGRES_DB=postgres',
        '--env', 'POSTGRES_HOST_AUTH_METHOD=trust',
        '--env', 'CHIRYPTO_POSTGRES_ADMIN_PASSWORD=',
        '--env', 'CHIRYPTO_APP_DB_PASSWORD=',
        '--env', 'CHIRYPTO_MARKET_DB_PASSWORD=',
        '--env', 'CHIRYPTO_ALERT_DB_PASSWORD=',
        'postgres:18.7-alpine')
    if ([string]::IsNullOrWhiteSpace(($containerOutput | Out-String).Trim())) {
        throw 'Docker did not return a container ID for the isolated restore test.'
    }
    $containerStarted = $true

    $ready = $false
    for ($attempt = 0; $attempt -lt 60; $attempt++) {
        & docker exec $containerName pg_isready --username=postgres --dbname=postgres | Out-Null
        if ($LASTEXITCODE -eq 0) {
            $ready = $true
            break
        }
        Start-Sleep -Seconds 1
    }
    if (-not $ready) {
        throw 'The isolated PostgreSQL server did not become ready within 60 seconds.'
    }
    $portBindings = Invoke-TestDocker -Stage 'loopback port allocation' -CaptureOutput -Arguments @('port', $containerName, '5432/tcp')
    $portBinding = @($portBindings | Where-Object { $_ -match '^127\.0\.0\.1:' } | Select-Object -First 1)
    if ($portBinding.Count -ne 1) {
        throw 'Docker did not allocate a loopback-only PostgreSQL test port.'
    }
    $hostPort = [int](($portBinding[0] -split ':')[-1])

    $roleSql = 'CREATE ROLE chirypto_admin LOGIN SUPERUSER; CREATE ROLE chirypto_app LOGIN; CREATE ROLE chirypto_market LOGIN; CREATE ROLE chirypto_alert LOGIN;'
    Invoke-TestDocker -Stage 'isolated service-role initialization' -Arguments @(
        'exec', $containerName, 'psql', '--username=postgres', '--dbname=postgres', '--set=ON_ERROR_STOP=1', '--command', $roleSql)

    $databaseSpecs = @(
        [PSCustomObject]@{ Database = 'app_db'; Role = 'chirypto_app' }
        [PSCustomObject]@{ Database = 'market_db'; Role = 'chirypto_market' }
        [PSCustomObject]@{ Database = 'alert_db'; Role = 'chirypto_alert' }
    )

    foreach ($spec in $databaseSpecs) {
        $ownerArgument = '--owner=' + $spec.Role
        $roleUsernameArgument = '--username=' + $spec.Role
        $sourceDatabaseArgument = '--dbname=' + $spec.Database
        $migrationDirectory = $spec.Database -replace '_db$', ''
        $seedSql = 'CREATE TABLE backup_restore_smoke (id integer PRIMARY KEY, payload text NOT NULL); INSERT INTO backup_restore_smoke (id, payload) VALUES (1, ''' + $spec.Database + ''');'

        Invoke-TestDocker -Stage "create isolated database $($spec.Database)" -Arguments @(
            'exec', $containerName, 'createdb', '--username=postgres', $ownerArgument, $spec.Database)
        Invoke-TestMigrations -Database $spec.Database -Role $spec.Role -MigrationDirectory $migrationDirectory -HostPort $hostPort
        Invoke-TestDocker -Stage "seed isolated database $($spec.Database)" -Arguments @(
            'exec', $containerName, 'psql', $roleUsernameArgument, $sourceDatabaseArgument, '--set=ON_ERROR_STOP=1', '--command', $seedSql)
    }

    $backupScript = Join-Path $PSScriptRoot 'backup-postgres.ps1'
    $backupOutput = & powershell -NoProfile -ExecutionPolicy Bypass -File $backupScript -PostgresContainerName $containerName
    if ($LASTEXITCODE -ne 0) {
        throw "The actual local backup script failed in the isolated container (exit code $LASTEXITCODE)."
    }
    $backupDirectoryLines = @($backupOutput | Where-Object { $_ -like 'Created three local PostgreSQL backups in the ignored protected directory: *' })
    if ($backupDirectoryLines.Count -ne 1) {
        throw 'The local backup script did not report exactly one generated backup directory.'
    }
    $backupDirectory = [System.IO.Path]::GetFullPath(([string]$backupDirectoryLines[0]).Substring('Created three local PostgreSQL backups in the ignored protected directory: '.Length))

    $restoreScript = Join-Path $PSScriptRoot 'restore-postgres.ps1'
    foreach ($spec in $databaseSpecs) {
        $targetDatabase = $spec.Database + '_restore_test'
        $roleUsernameArgument = '--username=' + $spec.Role
        $sourceDatabaseArgument = '--dbname=' + $spec.Database
        $targetDatabaseArgument = '--dbname=' + $targetDatabase
        $restoreOutput = & powershell -NoProfile -ExecutionPolicy Bypass -File $restoreScript -BackupDirectory $backupDirectory -Database $spec.Database -TargetDatabase $targetDatabase -PostgresContainerName $containerName
        if ($LASTEXITCODE -ne 0) {
            throw "The actual local restore script failed for '$($spec.Database)' (exit code $LASTEXITCODE)."
        }

        $verificationQuery = 'SELECT (SELECT COUNT(*) FROM goose_db_version WHERE is_applied)::text || '':'' || payload FROM backup_restore_smoke ORDER BY id'
        $actual = Invoke-TestDocker -Stage "verify restored schema and data for $($spec.Database)" -CaptureOutput -Arguments @(
            'exec', $containerName, 'psql', $roleUsernameArgument, $targetDatabaseArgument, '--tuples-only', '--no-align', '--command', $verificationQuery)
        $expected = Invoke-TestDocker -Stage "verify source schema and data for $($spec.Database)" -CaptureOutput -Arguments @(
            'exec', $containerName, 'psql', $roleUsernameArgument, $sourceDatabaseArgument, '--tuples-only', '--no-align', '--command', $verificationQuery)
        if (($actual | Out-String).Trim() -ne ($expected | Out-String).Trim() -or ($actual | Out-String).Trim() -eq '0:') {
            throw "Restored data verification failed for '$($spec.Database)'."
        }
    }

    $previousErrorPreference = $ErrorActionPreference
    $ErrorActionPreference = 'Continue'
    $duplicateRestoreOutput = & powershell -NoProfile -ExecutionPolicy Bypass -File $restoreScript -BackupDirectory $backupDirectory -Database app_db -TargetDatabase app_db_restore_test -PostgresContainerName $containerName 2>$null
    $duplicateRestoreExitCode = $LASTEXITCODE
    $ErrorActionPreference = $previousErrorPreference
    if ($duplicateRestoreExitCode -eq 0) {
        throw 'The restore script unexpectedly accepted an existing target database.'
    }

    Write-Output 'PostgreSQL custom-format backup/restore passed for isolated app_db, market_db, and alert_db samples.'
    Write-Output 'The test exercised all three actual Goose migration sets and both backup/restore scripts in an isolated container with a loopback-only port and tmpfs data directory; it did not access the Compose PostgreSQL service or its volume.'
}
finally {
    if ($backupDirectory) {
        $backupRoot = [System.IO.Path]::GetFullPath((Join-Path $PSScriptRoot '..\backups')).TrimEnd([System.IO.Path]::DirectorySeparatorChar) + [System.IO.Path]::DirectorySeparatorChar
        if ($backupDirectory.StartsWith($backupRoot, [System.StringComparison]::OrdinalIgnoreCase)) {
            Remove-Item -LiteralPath $backupDirectory -Recurse -Force -ErrorAction SilentlyContinue
        }
    }
    if ($containerStarted) {
        & docker stop --time 5 $containerName | Out-Null
        if ($LASTEXITCODE -ne 0) {
            Write-Warning 'The isolated test container did not stop cleanly; inspect only this generated test container before cleanup.'
        }
    }
}