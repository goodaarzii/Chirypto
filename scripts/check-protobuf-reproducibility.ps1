$ErrorActionPreference = 'Stop'

$repositoryRoot = Resolve-Path (Join-Path $PSScriptRoot '..')
$firstDescriptor = Join-Path $repositoryRoot 'marketdata.binpb'
$secondDescriptor = Join-Path $repositoryRoot 'marketdata.repeat.binpb'
$generatedDirectory = Join-Path $repositoryRoot 'api\proto\marketdata\v1'

function Get-GeneratedBindingHashes {
    param([string]$Directory)

    return @(Get-ChildItem -LiteralPath $Directory -Filter '*.pb.go' -File |
        Sort-Object Name |
        ForEach-Object { "$($_.Name):$((Get-FileHash -LiteralPath $_.FullName -Algorithm SHA256).Hash)" })
}

Push-Location $repositoryRoot
try {
    $bindingsBefore = Get-GeneratedBindingHashes $generatedDirectory
    if ($bindingsBefore.Count -eq 0) {
        throw 'Generated Go Protobuf bindings are missing.'
    }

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

    & go run 'github.com/bufbuild/buf/cmd/buf@v1.75.0' 'generate' 'api/proto' '--template' 'buf.gen.yaml'
    if ($LASTEXITCODE -ne 0) {
        throw 'Buf failed to generate Go Protobuf bindings.'
    }
    $bindingsAfterFirstGeneration = Get-GeneratedBindingHashes $generatedDirectory
    if (($bindingsBefore -join "`n") -ne ($bindingsAfterFirstGeneration -join "`n")) {
        throw 'Checked-in Go Protobuf bindings are stale; run the proto:generate task and review the result.'
    }

    & go run 'github.com/bufbuild/buf/cmd/buf@v1.75.0' 'generate' 'api/proto' '--template' 'buf.gen.yaml'
    if ($LASTEXITCODE -ne 0) {
        throw 'Buf failed to regenerate Go Protobuf bindings.'
    }
    $bindingsAfterSecondGeneration = Get-GeneratedBindingHashes $generatedDirectory
    if (($bindingsAfterFirstGeneration -join "`n") -ne ($bindingsAfterSecondGeneration -join "`n")) {
        throw 'Repeated Go Protobuf generation produced different output.'
    }

    Write-Host 'Protobuf descriptors and Go bindings are reproducible.'
}
finally {
    Remove-Item -LiteralPath $secondDescriptor -Force -ErrorAction SilentlyContinue
    Pop-Location
}