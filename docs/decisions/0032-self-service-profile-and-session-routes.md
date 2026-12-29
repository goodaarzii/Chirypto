# ADR 0032: Principal-derived profile and session routes

- Status: Accepted
- Date: 2026-12-22

## Context

Phase 12 requires an account profile and session-management view. The existing profile and session routes require `/users/{user_id}` even though the validated access principal already supplies the owner ID. ADR 0006 proposed principal-derived `/me` routes but did not change the contract.

## Decision

- Add `GET /api/v1/me/profile`, `GET /api/v1/me/sessions`, and `DELETE /api/v1/me/sessions/{session_id}`.
- Derive owner and target IDs exclusively from the validated authentication principal. The only path ID accepted by the new routes is the selected `session_id` resource identifier.
- Reuse the existing application service and owner-scoped repository operations; add no schema or migration changes.
- Keep the existing `/api/v1/users/{user_id}/profile` and `/sessions` routes compatible. They continue to reject mismatched owners and do not become administrative routes.
- Return `Cache-Control: no-store`; preserve bounded session pagination and idempotent `204` revocation behavior.

## Consequences

- Browser clients can read profile/session state and revoke a selected session without storing or resending a user ID.
- No administrative cross-user profile or session capability is added.
- OpenAPI and handler tests cover authentication, principal-derived IDs, paging, and selected-session revocation.