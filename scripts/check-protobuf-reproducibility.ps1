$ErrorActionPreference = 'Stop'

$repositoryRoot = Resolve-Path (Join-Path $PSScriptRoot '..')
$firstDescriptor = Join-Path $repositoryRoot 'marketdata.binpb'
$secondDescriptor = Join-Path $repositoryRoot 'marketdata.repeat.binpb'

Push-Location $repositoryRoot
try {
    & go run 'github.com/bufbuild/buf/cmd/buf@v1.75.0' 'build' 'api/proto' '--as-file-descriptor-set' '--output' $firstDescriptor
    if ($LASTEXITCODE -ne 0) {
        throw 'Buf failed to generate the first Protobuf descriptor.'
    }

    & go run 'github.com/bufbuild/buf/cmd/buf@v1.75.0' 'build' 'api/proto' '--as-file-descriptor-set' '--output' $secondDescriptor
    if ($LASTEXITCODE -ne 0) {
        throw 'Buf failed to generate the second Protobuf descriptor.'
    }

    $firstHash = (Get-FileHash -LiteralPath $firstDescriptor -Algorithm SHA256).Hash
    $secondHash = (Get-FileHash -LiteralPath $secondDescriptor -Algorithm SHA256).Hash
    if ($firstHash -ne $secondHash) {
        throw 'Repeated Protobuf descriptor generation produced different output.'
    }

    Write-Host 'Protobuf descriptor generation is reproducible.'
}
finally {
    Remove-Item -LiteralPath $secondDescriptor -Force -ErrorAction SilentlyContinue
    Pop-Location
}