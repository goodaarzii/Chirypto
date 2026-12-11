$ErrorActionPreference = 'Stop'

$repositoryRoot = Resolve-Path (Join-Path $PSScriptRoot '..')
Push-Location $repositoryRoot
try {
    if (Test-Path -LiteralPath 'sqlc.yaml') {
        $trackedDiffBefore = @(& git diff --binary) -join "`n"
        if ($LASTEXITCODE -ne 0) {
            throw 'Unable to inspect tracked changes before SQLC generation.'
        }
        $untrackedFilesBefore = @(& git ls-files --others --exclude-standard)
        if ($LASTEXITCODE -ne 0) {
            throw 'Unable to inspect untracked files before SQLC generation.'
        }

        & go run 'github.com/sqlc-dev/sqlc/cmd/sqlc@v1.30.0' 'generate'
        if ($LASTEXITCODE -ne 0) {
            throw 'SQLC generation failed.'
        }

        $trackedDiffAfter = @(& git diff --binary) -join "`n"
        if ($LASTEXITCODE -ne 0) {
            throw 'Unable to inspect tracked changes after SQLC generation.'
        }
        $untrackedFilesAfter = @(& git ls-files --others --exclude-standard)
        if ($LASTEXITCODE -ne 0) {
            throw 'Unable to inspect untracked files after SQLC generation.'
        }

        $newUntrackedFiles = @(Compare-Object -ReferenceObject $untrackedFilesBefore -DifferenceObject $untrackedFilesAfter | Where-Object SideIndicator -eq '=>')
        if ($trackedDiffBefore -ne $trackedDiffAfter -or $newUntrackedFiles.Count -gt 0) {
            throw 'SQLC generation changed generated output; regenerate and commit the reproducible output.'
        }

        Write-Host 'SQLC generated output is up to date.'
    }
    else {
        Write-Host 'SQLC generation check skipped: sqlc.yaml and SQL query/schema sources have not been introduced.'
    }

    foreach ($service in @('app', 'market', 'alert')) {
        $migrationDirectory = Join-Path $repositoryRoot "db/migrations/$service"
        $migrationFiles = @(Get-ChildItem -LiteralPath $migrationDirectory -File -Filter '*.sql')
        if ($migrationFiles.Count -eq 0) {
            Write-Host ('Goose validation skipped for {0}: no SQL migrations exist.' -f $service)
            continue
        }

        & go run 'github.com/pressly/goose/v3/cmd/goose@v3.28.0' '-dir' $migrationDirectory 'validate'
        if ($LASTEXITCODE -ne 0) {
            throw "Goose migration validation failed for $service."
        }
    }
}
finally {
    Pop-Location
}