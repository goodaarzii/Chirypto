# ADR 0006: Self-service API identity and resource addressing

- Status: Partially implemented; profile and session routes accepted in ADR 0032
- Date: 2026-12-14

## Context

The current profile, preference, and session endpoints use `/api/v1/users/{user_id}/...`. The API checks that the path ID matches the validated bearer principal and applies owner-scoped repository queries, so this is not an authorization bypass. However, the client must keep and resend an identity value already available to the server from the authenticated session. A frontend should not need that redundant state for self-service requests.

## Proposed direction

- For self-service operations, derive the caller's user ID from the validated access token and active session on the server. Prefer routes such as `/api/v1/me/profile`, `/api/v1/me/preferences`, and `/api/v1/me/sessions` (including `/api/v1/me/sessions/{session_id}` for a selected session).
- Do not accept a client-supplied user ID as proof of identity or authorization. Continue to accept resource IDs when they identify the object requested, and enforce ownership in the application and repository boundaries.
- Keep administrative operations separate from self-service routes, require explicit server-side roles/permissions, and audit sensitive actions. Do not implement an admin role or endpoints until a concrete use case is approved.
- Before frontend account flows consume these APIs, implement and document the self-service routes, update OpenAPI, and add authentication/ownership-negative tests. Add routes compatibly first; decide separately whether and when the existing `/api/v1/users/{user_id}/...` routes are deprecated.

## Consequences and open decisions

- This proposal does not change current endpoints or add admin functionality.
- The existing ID-based self-service endpoints remain supported as currently documented until a separate implementation and compatibility decision is made.
- The API contract must be settled before frontend account/profile, preference, or session flows are wired; unrelated frontend setup and public market-data views need not wait.