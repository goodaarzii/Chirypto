$ErrorActionPreference = 'Stop'

$composeConfig = docker compose config --format json
if ($LASTEXITCODE -ne 0) {
    throw 'Unable to load the resolved Compose configuration.'
}

$postgresService = ($composeConfig | ConvertFrom-Json).services.postgres
$postgresImage = [string]$postgresService.image
$postgresEnvironment = $postgresService.environment
if ([string]::IsNullOrWhiteSpace($postgresImage)) {
    throw 'The PostgreSQL image is missing from the resolved Compose configuration.'
}

$previousPassword = $env:PGPASSWORD
try {
    $connections = @(
        @{ Database = 'app_db'; User = 'chirypto_app'; Password = [string]$postgresEnvironment.CHIRYPTO_APP_DB_PASSWORD }
        @{ Database = 'market_db'; User = 'chirypto_market'; Password = [string]$postgresEnvironment.CHIRYPTO_MARKET_DB_PASSWORD }
        @{ Database = 'alert_db'; User = 'chirypto_alert'; Password = [string]$postgresEnvironment.CHIRYPTO_ALERT_DB_PASSWORD }
    )

    foreach ($connection in $connections) {
        if ([string]::IsNullOrWhiteSpace($connection.Password)) {
            throw "The password for database '$($connection.Database)' is missing from the resolved Compose configuration."
        }

        $env:PGPASSWORD = $connection.Password
        & docker run --rm --add-host 'host.docker.internal:host-gateway' --env 'PGPASSWORD' $postgresImage 'psql' '-h' 'host.docker.internal' '-p' '5432' '-U' $connection.User '-d' $connection.Database '-w' '-c' 'SELECT current_user, current_database();'
        if ($LASTEXITCODE -ne 0) {
            throw "PostgreSQL role '$($connection.User)' could not connect through the published host port."
        }
    }
}
finally {
    if ($null -eq $previousPassword) {
        Remove-Item Env:PGPASSWORD -ErrorAction SilentlyContinue
    }
    else {
        $env:PGPASSWORD = $previousPassword
    }
}