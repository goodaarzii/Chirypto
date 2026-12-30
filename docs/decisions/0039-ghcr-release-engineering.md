# ADR 0039: GHCR release artifacts and digest promotion

- Status: Accepted
- Date: 2026-12-30

## Context

Phase 19 needs a repeatable, auditable image release path. The repository already uses GitHub Actions, the module identifies the GitHub owner/repository, and the Helm chart supports `image.digests`. No persistent test or production host has been selected, so the release test uses an ephemeral CI cluster and production deployment remains separate.

## Decision

- Publish the six chart images to `ghcr.io/<owner>/<repository>/<image>` from stable `vMAJOR.MINOR.PATCH` tags.
- Enforce the stable tag format before building release candidates, with CI fixtures covering canonical versions, prereleases, build metadata, and leading-zero components.
- Gate image building on the existing Go, contract, dependency, and Gitleaks jobs. Build `linux/amd64` and `linux/arm64` candidates with source/version/commit OCI labels and BuildKit SBOM/provenance attestations; resolve and scan both child-manifest digests for high and critical vulnerabilities with Trivy `v0.77.0`.
- Wait for every image scan before promoting any version tag. Validate each scan record's expected image, chart key, candidate tag, release version, commit, and digest before using it; refuse to overwrite an existing version tag and publish a workflow artifact with the scanned digests and Helm values that pin those digests.
- Keep scan-record validation in a shared script and exercise it in CI with valid and malformed/mismatched fixtures before release jobs can run.
- Generate the deployable digest-pinned Helm values through a shared renderer that revalidates the complete six-image record set; exercise the exact release mapping and missing-record failure in CI.
- Grant `packages: write` only to release jobs and authenticate with the short-lived workflow `GITHUB_TOKEN`; do not store a registry password or PAT. Release checkout does not persist Git credentials.
- Keylessly sign each promoted image digest with Cosign using the GitHub Actions OIDC identity. Require signature verification against the exact `.github/workflows/ci.yml@refs/tags/<version>` certificate identity and `https://token.actions.githubusercontent.com` issuer before generating the deployable Helm values artifact.
- After promotion, deploy the digest-pinned artifact in a fresh, ephemeral GitHub-hosted Cilium-backed kind cluster. Use only a job-scoped `packages: read` token to create temporary GHCR pull Secrets, run authenticated smoke checks and a Helm revision rollback, then destroy the cluster with the runner. This avoids selecting or provisioning a persistent test cluster.
- Keep production deployment and a production GitHub Environment with required reviewers deferred until the final deployment/release stage and an approved target/reviewer policy exist.

## Consequences

- A release is traceable to its source commit and deployable by the multi-architecture index digest whose `linux/amd64` and `linux/arm64` child manifests both passed scanning, without relying on a mutable `latest` tag.
- The workflow is not a cross-package transaction. A GHCR or runner failure during final tag promotion can leave some version tags published; the workflow emits no complete release-values artifact unless all promotions succeed. Operators must inspect the run and existing tags before any recovery attempt.
- The workflow prevents tag reuse through its collision check, but repository owners must configure a `v*` Git tag ruleset and restrict package administration to prevent out-of-band tag deletion or replacement.
- The ephemeral kind job verifies the released digest-pinned images and Helm rollback mechanics, but it does not provide a persistent hosted test environment or verify migration compatibility across different application versions. Production deployment and its required-reviewer environment remain deferred.
- No long-lived signing key is stored; GitHub's short-lived OIDC-backed identity is used for signatures. The first hosted attempt (`v0.1.1`, commit `6c70803`) passed CI and built/scanned five images, but the migrator build failed because `go install` cannot cross-compile with `GOBIN` set. Promotion, signing, artifact publication, and hosted deployment were skipped; the fix uses `go build -o` and passed a local two-platform Buildx build. The immutable failed tag is not reused.

## Operator verification

Before the first release, the repository owner must complete this repository-side preflight:

- Create an active tag ruleset targeting `v*`. Restrict updates and deletions, and limit tag creation and any bypass to approved release maintainers.
- Keep the repository or organization default `GITHUB_TOKEN` permissions read-only. Confirm the workflow can write only to the intended GHCR packages through its job-scoped `packages: write` permission; restrict package administration and do not add a PAT.
- After a tag-triggered run succeeds, confirm the `chirypto-release-<version>` artifact exists and contains all six image references and digests. Check the workflow summary for the corresponding source commit before treating the artifact as deployable.
- Confirm the tag-triggered `release-test` job completed its Cilium kind deployment, authenticated smoke checks, Helm revision rollback, and post-rollback smoke checks. The cluster and runner-only test credentials are ephemeral; this is not production evidence.
- If promotion fails after some version tags were created, inspect the run and registry before any recovery attempt. Do not delete or overwrite a partial release as an automatic retry strategy.

Before deployment, verify an image digest from the release values artifact with the same repository, workflow, and tag identity used by the signing job. For example, set `RELEASE_VERSION`, `IMAGE_REF`, and `DIGEST` to values from the approved release, then run:

```sh
cosign verify "$IMAGE_REF@$DIGEST" \
  --certificate-identity "https://github.com/goodaarzii/Chirypto/.github/workflows/ci.yml@refs/tags/$RELEASE_VERSION" \
  --certificate-oidc-issuer 'https://token.actions.githubusercontent.com'
```

The repository path and release tag are trust-policy inputs; do not broaden them to arbitrary workflows, branches, or issuers.

## References

- [GitHub: Publishing Docker images](https://docs.github.com/en/actions/publishing-packages/publishing-docker-images)
- [GitHub: Available rules for rulesets](https://docs.github.com/en/repositories/configuring-branches-and-merges-in-your-repository/managing-rulesets/available-rules-for-rulesets)
- [GitHub: Managing Actions settings and `GITHUB_TOKEN` permissions](https://docs.github.com/en/repositories/managing-your-repositorys-settings-and-features/enabling-features-for-your-repository/managing-github-actions-settings-for-a-repository)
- [GitHub: Publishing and installing a package with Actions](https://docs.github.com/en/packages/managing-github-packages-using-github-actions-workflows/publishing-and-installing-a-package-with-github-actions)
- [Docker Buildx: SBOM and provenance attestations](https://docs.docker.com/build/metadata/attestations/)
- [Sigstore: Cosign in CI](https://docs.sigstore.dev/quickstart/quickstart-ci/)
- [Trivy: GitHub Actions](https://github.com/aquasecurity/trivy-action)