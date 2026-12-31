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
- The active `refs/tags/v*` ruleset blocks tag creation, update, and deletion for ordinary writers; repository administrators retain an always-bypass path, which was used for the approved `v0.1.2` tag. Keep administrator membership limited to approved release maintainers. The repository's default `GITHUB_TOKEN` permission is confirmed read-only.
- The ephemeral kind job verifies the released digest-pinned images and Helm rollback mechanics, but it does not provide a persistent hosted test environment or verify migration compatibility across different application versions. Production deployment and its required-reviewer environment remain deferred.
- No long-lived signing key is stored; GitHub's short-lived OIDC-backed identity is used for signatures. The first hosted attempt (`v0.1.1`, commit `6c70803`) passed CI and built/scanned five images, but the migrator build failed because `go install` cannot cross-compile with `GOBIN` set. The fix uses `go build -o` and passed a local two-platform Buildx build; the immutable failed tag was not reused. The subsequent `v0.1.2` release run (`52647760516`) succeeded end to end: six image builds/scans, digest promotion, signature verification, release artifact publication, ephemeral Cilium kind deployment, authenticated smoke checks, Helm revision rollback, and post-rollback smoke checks. This does not verify production or migration compatibility across different application versions.

## Operator verification

Review these repository-side controls before each stable release:

- Confirm the active `v*` ruleset still blocks creation, updates, and deletion for ordinary writers; limit administrator bypass to approved release maintainers.
- Keep the repository or organization default `GITHUB_TOKEN` permission read-only. The release job uses only job-scoped `packages: write` and the test job `packages: read`; do not add a PAT to the workflow.
- Confirm GHCR package-administrator access is limited to approved maintainers. This session could not inspect package settings because GitHub denied the fine-grained token's package API request; the owner must verify this setting in GitHub.
- Confirm the `chirypto-release-<version>` artifact contains all six image references and digests, and check the workflow summary for the source commit before treating it as deployable. For `v0.1.2`, run `52647760516` completed successfully and published the artifact.
- Confirm the tag-triggered `release-test` job completed its Cilium kind deployment, authenticated smoke checks, Helm revision rollback, and post-rollback smoke checks. The `v0.1.2` job passed; its cluster and runner-only credentials were ephemeral, not production evidence.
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