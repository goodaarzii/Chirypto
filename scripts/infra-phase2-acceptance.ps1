$ErrorActionPreference = 'Stop'

$testProject = 'chirypto-phase2-acceptance'
$testVolumeFilter = "name=${testProject}_"
$existingVolumes = @(docker volume ls --quiet --filter $testVolumeFilter)
if ($LASTEXITCODE -ne 0) {
    throw 'Unable to inspect Docker volumes before the acceptance run.'
}

$existingContainers = @(docker compose --project-name $testProject ps --all --quiet)
if ($LASTEXITCODE -ne 0) {
    throw 'Unable to inspect the acceptance Compose project before the run.'
}

if ($existingVolumes.Count -gt 0 -or $existingContainers.Count -gt 0) {
    throw "The isolated acceptance project already has containers or volumes; inspect '$testProject' before retrying. No volumes were removed."
}

$originalServices = @(
    docker compose ps --services --filter status=running |
        Where-Object { -not [string]::IsNullOrWhiteSpace($_) }
)
if ($LASTEXITCODE -ne 0) {
    throw 'Unable to inspect the current Compose stack before the acceptance run.'
}
if ($originalServices.Count -ne 0 -and $originalServices.Count -ne 3) {
    throw 'Start all three local dependencies or stop them all before running acceptance; partial stacks are left unchanged.'
}

docker compose config --quiet
if ($LASTEXITCODE -ne 0) {
    throw 'The local Compose configuration is invalid.'
}

function Invoke-Compose {
    param([string[]]$Arguments)

    & docker compose @Arguments
    if ($LASTEXITCODE -ne 0) {
        throw "docker compose $($Arguments -join ' ') failed."
    }
}

function Invoke-ServiceChecks {
    Invoke-Compose -Arguments @('-p', $testProject, 'exec', '-T', 'postgres', 'sh', '-ec', 'PGPASSWORD="$CHIRYPTO_APP_DB_PASSWORD" psql -h 127.0.0.1 -U chirypto_app -d app_db -w -v ON_ERROR_STOP=1 -c "SELECT current_user, current_database();"')
    Invoke-Compose -Arguments @('-p', $testProject, 'exec', '-T', 'postgres', 'sh', '-ec', 'PGPASSWORD="$CHIRYPTO_MARKET_DB_PASSWORD" psql -h 127.0.0.1 -U chirypto_market -d market_db -w -v ON_ERROR_STOP=1 -c "SELECT current_user, current_database();"')
    Invoke-Compose -Arguments @('-p', $testProject, 'exec', '-T', 'postgres', 'sh', '-ec', 'PGPASSWORD="$CHIRYPTO_ALERT_DB_PASSWORD" psql -h 127.0.0.1 -U chirypto_alert -d alert_db -w -v ON_ERROR_STOP=1 -c "SELECT current_user, current_database();"')

    $isolationQuery = "SELECT has_database_privilege('chirypto_app', 'app_db', 'CONNECT') AND NOT has_database_privilege('chirypto_app', 'market_db', 'CONNECT') AND NOT has_database_privilege('chirypto_app', 'alert_db', 'CONNECT') AND has_database_privilege('chirypto_market', 'market_db', 'CONNECT') AND NOT has_database_privilege('chirypto_market', 'app_db', 'CONNECT') AND NOT has_database_privilege('chirypto_market', 'alert_db', 'CONNECT') AND has_database_privilege('chirypto_alert', 'alert_db', 'CONNECT') AND NOT has_database_privilege('chirypto_alert', 'app_db', 'CONNECT') AND NOT has_database_privilege('chirypto_alert', 'market_db', 'CONNECT');"
    $isolationResult = & docker compose '-p' $testProject 'exec' '-T' 'postgres' 'psql' '-U' 'chirypto_admin' '-d' 'postgres' '-Atc' $isolationQuery
    if ($LASTEXITCODE -ne 0 -or $isolationResult.Trim() -ne 't') {
        throw 'PostgreSQL database-role isolation was not initialized as expected.'
    }

    Invoke-Compose -Arguments @('-p', $testProject, 'exec', '-T', 'redis', 'sh', '-ec', 'REDISCLI_AUTH="$CHIRYPTO_REDIS_PASSWORD" redis-cli ping | grep -q PONG')

    & powershell -NoProfile -ExecutionPolicy Bypass -File (Join-Path $PSScriptRoot 'infra-check-nats.ps1')
    if ($LASTEXITCODE -ne 0) {
        throw 'NATS CLI authentication or JetStream stream listing failed.'
    }
}

$restoreOriginalStack = $originalServices.Count -eq 3
try {
    if ($restoreOriginalStack) {
        Invoke-Compose -Arguments @('stop')
    }

    for ($attempt = 1; $attempt -le 2; $attempt++) {
        Write-Host "Clean-volume initialization attempt $attempt of 2."
        Invoke-Compose -Arguments @('-p', $testProject, 'up', '--detach', '--wait')
        Invoke-ServiceChecks

        Write-Host 'Restarting all dependencies and checking recovery.'
        Invoke-Compose -Arguments @('-p', $testProject, 'restart', 'postgres', 'redis', 'nats')
        Invoke-Compose -Arguments @('-p', $testProject, 'up', '--detach', '--wait')
        Invoke-ServiceChecks

        Invoke-Compose -Arguments @('-p', $testProject, 'down', '--volumes', '--remove-orphans')
    }
}
finally {
    & docker compose --project-name $testProject down --volumes --remove-orphans
    $cleanupExitCode = $LASTEXITCODE

    if ($restoreOriginalStack) {
        & docker compose up --detach --wait
        $restoreExitCode = $LASTEXITCODE
        if ($restoreExitCode -ne 0) {
            throw 'The original Compose stack could not be restored; run task infra:up and inspect task infra:status.'
        }
    }

    if ($cleanupExitCode -ne 0) {
        throw 'Could not remove the isolated acceptance project resources.'
    }
}

Write-Host 'Phase 2 clean initialization and dependency recovery checks passed.'