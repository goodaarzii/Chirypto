# ADR 0003: Authentication audit events

- Status: Accepted for the Phase 5 authentication follow-up
- Date: 2026-12-13

## Context

Phase 5 requires security-relevant activity to be observable. Audit records must not disclose passwords, access/refresh tokens, idempotency keys, or unnecessary personal data, and successful security-sensitive state changes must not commit without their corresponding audit record.

## Decision

- Store a constrained set of authentication events in the Public API-owned `auth_audit_events` table: registration success, login success/failure, refresh rotation/reuse detection, and session revocation.
- Persist event type, UTC occurrence time, and internal user/session IDs only where the event is associated with a known identity and session. Failed login events contain neither ID so unknown-account and wrong-password failures are indistinguishable in stored audit data.
- Insert success, rotation/replay, and revocation events in the same database transaction as their state changes. Persist failed-login events separately because the account may not exist; reject the login with service unavailable if this audit write fails.
- Do not add a public audit-read endpoint or store request payloads, emails, IP addresses, credential values, or client-supplied idempotency keys.
- Treat this as an application audit trail, not a tamper-proof archive. Database access controls, retention, review, export, and integrity monitoring require operational design before production use.

## Consequences

- Audited state changes roll back if their event cannot be inserted, avoiding unaudited successful mutation.
- Failed logins remain uncorrelated to an account in the audit table, intentionally limiting investigation detail to event counts and time.
- Audit rows reference their session and user through a composite foreign key; they must be removed before those rows can be deleted in test cleanup or a future retention workflow.
- The schema does not define a retention policy or administrative access workflow; these are follow-up decisions, not implied by this implementation.
- The Goose down migration drops the audit table and all recorded events; take a backup and do not roll it back if audit history must be retained.