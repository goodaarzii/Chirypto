# Security incident and credential-rotation runbook

This repository-level runbook covers initial response and the credential behavior implemented in the codebase. It is not a substitute for the deployment provider's emergency procedures: production secret-manager access, database credential swaps, Redis identities, NATS ACLs, ingress changes, and workload rollout commands must be completed and reviewed for the chosen environment before public launch.

## Suspected credential exposure

1. **Start an incident record.** Assign an incident lead and record the discovery time in UTC, affected environment, suspected credential class, known consumers, and actions taken. Never copy a secret value, token, or sensitive payload into the incident record, chat, shell history, or logs.
2. **Limit further exposure.** Restrict access to the affected secret and relevant logs/artifacts. Preserve only necessary evidence with access controls; do not make public copies of build artifacts, backups, or logs that may contain credentials.
3. **Identify the issuer and consumers.** Consult the environment's secret inventory and deployment inventory. Confirm which active workloads read the credential and whether the issuer supports overlapping credentials or immediate revocation. If consumers or revocation behavior are unknown, escalate to the service owner before changing state.
4. **Contain at the issuer.** Issue a replacement or revoke the exposed credential according to the credential-specific section below. For a confirmed compromise, do not roll back to the compromised value merely to restore service; use the approved outage/failover procedure instead.
5. **Replace and verify.** Deploy the replacement to every intended consumer, verify readiness and a representative authorized operation, then verify the old credential is rejected where revocation is supported. Do not use the secret itself as verification output.
6. **Close with evidence.** Record secret/key identifiers (not values), affected consumers, UTC rollout and revocation times, verification results, remaining exposure window, and follow-up actions. Keep the incident open if revocation or all-consumer rollout cannot be demonstrated.

## Routine rotation procedure

1. Identify the owner, environment, secret identifier, affected services, maintenance/rollback plan, and a secure verification method.
2. Generate or request the replacement through the approved secret manager or credential issuer. Keep the value out of source control, `.env.example`, tickets, CI output, and command history.
3. Stage the replacement according to that credential's overlap requirements. Update only the intended service identities and preserve least privilege.
4. Roll out/restart the affected workloads in a controlled manner. The Go services load configuration during startup; this repository does not implement runtime credential reload.
5. Check service readiness and the dependency-specific operation, then revoke the old credential at its issuer once all consumers are confirmed on the replacement.
6. Confirm the old credential no longer authenticates, review error/availability signals, and document key IDs, secret references, times, consumers, and results without recording secret values.

If the replacement fails, roll back only when the old credential is known not to be compromised and the rollback is authorized. Otherwise keep the old credential revoked and follow the environment's recovery procedure.

## Credential-specific considerations

| Credential | Repository-supported behavior | Required operator action |
|---|---|---|
| Local Grafana administrator | Compose supplies `GF_SECURITY_ADMIN_PASSWORD` from ignored `.env`; Grafana sets the configured admin password on first run and the `grafana_data` volume persists the initialized account. | If exposed, treat it as compromised. Change the persistent account through the authenticated local UI or Grafana CLI using `--password-from-stdin`, update `.env` to the same replacement for future bootstrap, and verify without printing the value. Changing `.env` alone does not reset an initialized account; preserve the volume. See [Grafana CLI](https://grafana.com/docs/grafana/latest/administration/cli/). |
| API JWT signer | API uses `CHIRYPTO_AUTH_JWT_ACTIVE_KEY_ID`, `CHIRYPTO_AUTH_JWT_SIGNING_KEY`, and `CHIRYPTO_AUTH_JWT_PUBLIC_KEYS`; Realtime uses the public-key ring only. Signing and verification configuration is read at process start. | For routine rotation, publish the new public key to API and Realtime verification rings before switching the API signer. Keep the previous public key available for at least the 15-minute access-token lifetime. For a compromised signer, remove its public key from every verifier promptly; expect tokens signed by it to fail, and assess related user-session exposure separately. See [authentication key rotation](authentication.md#key-configuration-and-rotation). |
| Refresh derivation key | API accepts a key ring and active key ID through `CHIRYPTO_AUTH_REFRESH_DERIVATION_ACTIVE_KEY_ID` and `CHIRYPTO_AUTH_REFRESH_DERIVATION_KEYS`. The key ID is persisted with refresh-session state to support idempotent recovery. | For routine rotation, add the new key, switch the active ID, and retain old keys for at least 30 days after last use. Removing a key early can prevent recovery of a matching in-flight/previous refresh operation. If a key is compromised and must be removed immediately, expect affected retries to require recovery or reauthentication; evaluate session impact before closing the incident. |
| PostgreSQL credentials | Each service uses its configured database URL; local bootstrap roles are separated by database. No production password-rotation automation or dual-credential rollout is defined here. | Follow the chosen database platform's reviewed credential-swap procedure for the specific service role. Verify the owning workload can connect and other service roles remain denied; do not infer production grants from local Compose checks. |
| Redis credentials | API and Realtime depend on Redis for rate limits and other security controls; limiter failures fail closed. No production identity/ACL rotation procedure is defined here. | Coordinate the provider-side credential change with all consumers and verify authentication plus the required key-prefix permissions. Confirm expected fail-closed behavior and readiness before revoking the old credential. |
| NATS credentials | Production configuration requires credentialed TLS URLs, but this repository does not define production per-service identities or broker-enforced subject ACLs. | Do not treat rotating a shared credential as least-privilege remediation. Establish distinct service identities and broker-enforced publish/subscribe permissions, then validate allowed and denied operations as a deployment-owned procedure. |

## Required deployment-specific additions before launch

- Record the secret-manager and issuer locations, authorized operators, break-glass access path, and audit-log location without placing secret values in this document.
- Add environment-specific rollout/restart and rollback instructions for API, Realtime, Market Data, and Alert Worker.
- Define and test database, Redis, NATS, TLS certificate, and ingress credential rotation procedures, including revocation and outage behavior.
- Test the production procedure in a non-production environment and record results. Local Compose checks and source-level key-ring behavior do not demonstrate production rotation or access controls.