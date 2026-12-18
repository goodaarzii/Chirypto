# ADR 0019: Realtime canonical asset validation

- Status: Accepted
- Date: 2026-12-18

## Context

The Realtime Gateway previously accepted syntactically valid UUIDs without confirming that they identify canonical assets. A subscription for an unknown asset would be acknowledged but could never receive quote updates. Market Data owns canonical asset identity and already exposes the read-only `GetAsset` operation over its internal gRPC contract.

## Decision

- Permit the Realtime Gateway to call Market Data's existing `GetAsset` operation when validating a subscribe request; do not add a new database dependency or protobuf method.
- Validate every requested asset before acknowledging or recording the subscription. If any asset is not found, reject the complete request with `ASSET_NOT_FOUND`; if a lookup fails or times out, reject it with `MARKET_DATA_UNAVAILABLE`. Failed validation must not change subscription state.
- Limit the total asset-lookup time for one subscribe request to five seconds. Each gRPC call retains the existing bounded RPC deadline.
- Use the existing Market Data gRPC target and CA configuration. Production Realtime deployments must use mutual TLS with a dedicated Realtime client certificate and private key; plaintext remains limited to local development and tests.
- Do not cache asset existence in the gateway. Market Data remains authoritative, and every new subscription is checked against its current catalog.

## Consequences

- The internal communication topology includes Realtime-to-Market-Data gRPC reads for canonical validation; the existing REST snapshot and NATS quote delivery contracts are unchanged.
- Market Data outages prevent new subscriptions but do not invalidate existing subscriptions or disconnect established clients. Clients receive a stable protocol error without infrastructure details.
- A subscribe request for many assets can incur multiple bounded gRPC calls. The five-second aggregate deadline bounds the client-visible wait; future global connection/request rate limits remain separate work.
- Production configuration and Market Data's trusted client CA must include the dedicated Realtime certificate identity. The gateway still has no Market Data database access.