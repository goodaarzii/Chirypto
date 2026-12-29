# ADR 0039: GHCR release artifacts and digest promotion

- Status: Accepted
- Date: 2026-12-30

## Context

Phase 19 needs a repeatable, auditable image release path. The repository already uses GitHub Actions, the module identifies the GitHub owner/repository, and the Helm chart supports `image.digests`. No production host or hosted test environment has been selected, so registry publication must remain separate from deployment.

## Decision

- Publish the six chart images to `ghcr.io/<owner>/<repository>/<image>` from stable `vMAJOR.MINOR.PATCH` tags.
- Gate image building on the existing Go, contract, dependency, and Gitleaks jobs. Build `linux/amd64` and `linux/arm64` candidates with source/version/commit OCI labels and BuildKit SBOM/provenance attestations; resolve and scan both child-manifest digests for high and critical vulnerabilities with Trivy `v0.77.0`.
- Wait for every image scan before promoting any version tag. Refuse to overwrite an existing version tag and publish a workflow artifact with the scanned digests and Helm values that pin those digests.
- Grant `packages: write` only to release jobs and authenticate with the short-lived workflow `GITHUB_TOKEN`; do not store a registry password or PAT. Release checkout does not persist Git credentials.
- Keylessly sign each promoted image digest with Cosign using the GitHub Actions OIDC identity. Require signature verification against the exact `.github/workflows/ci.yml@refs/tags/<version>` certificate identity and `https://token.actions.githubusercontent.com` issuer before generating the deployable Helm values artifact.
- Keep Helm deployment and rollback validation in the local Cilium-backed kind workflow until a hosted test environment and its permissions/approvals are explicitly chosen. Production deployment remains deferred to the final deployment/release stage.

## Consequences

- A release is traceable to its source commit and deployable by the multi-architecture index digest whose `linux/amd64` and `linux/arm64` child manifests both passed scanning, without relying on a mutable `latest` tag.
- The workflow is not a cross-package transaction. A GHCR or runner failure during final tag promotion can leave some version tags published; the workflow emits no complete release-values artifact unless all promotions succeed. Operators must inspect the run and existing tags before any recovery attempt.
- The workflow prevents tag reuse through its collision check, but repository owners must configure a `v*` Git tag ruleset and restrict package administration to prevent out-of-band tag deletion or replacement.
- The workflow does not deploy to a hosted test/production cluster, implement a production manual-approval environment, or verify migration compatibility across different application versions. Local kind rollback uses identical image contents and proves only Helm mechanics.
- No long-lived signing key is stored; GitHub's short-lived OIDC-backed identity is used for signatures. A hosted tag-triggered release has not yet demonstrated that the repository's GHCR permissions, OIDC trust, signatures, and verification gate work end to end.

## Operator verification

Before deployment, verify an image digest from the release values artifact with the same repository, workflow, and tag identity used by the signing job. For example, set `RELEASE_VERSION`, `IMAGE_REF`, and `DIGEST` to values from the approved release, then run:

```sh
cosign verify "$IMAGE_REF@$DIGEST" \
  --certificate-identity "https://github.com/goodaarzii/Chirypto/.github/workflows/ci.yml@refs/tags/$RELEASE_VERSION" \
  --certificate-oidc-issuer 'https://token.actions.githubusercontent.com'
```

The repository path and release tag are trust-policy inputs; do not broaden them to arbitrary workflows, branches, or issuers.

## References

- [GitHub: Publishing Docker images](https://docs.github.com/en/actions/publishing-packages/publishing-docker-images)
- [Docker Buildx: SBOM and provenance attestations](https://docs.docker.com/build/metadata/attestations/)
- [Sigstore: Cosign in CI](https://docs.sigstore.dev/quickstart/quickstart-ci/)
- [Trivy: GitHub Actions](https://github.com/aquasecurity/trivy-action)