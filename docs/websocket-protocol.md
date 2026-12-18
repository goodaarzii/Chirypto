# WebSocket protocol

The initial message schema is `api/websocket/v1/messages.schema.json`. It defines client `subscribe`, `unsubscribe`, and `ping` messages, plus server `subscribed`, `quote_update`, `error`, and `pong` messages. Quote prices are non-negative decimal strings; quote updates retain provider identity, event/receive/process timestamps, and a stale-data flag.

## Authentication

Clients connect to `/ws` and send the existing short-lived access JWT in the HTTP `Authorization: Bearer` header during the WSS handshake. The gateway validates its signature and claims using the `CHIRYPTO_AUTH_JWT_PUBLIC_KEYS` verification-key ring only; it must never receive the API signing key. Missing, invalid, or expired credentials are rejected before the connection is upgraded. Credentials must not be sent in a URL, query parameter, or WebSocket message; query parameters are currently unsupported.

The gateway does not read API-owned session data. A token revoked after issuance can therefore remain usable until its JWT expiry, at most 15 minutes after issuance. A connection closes when its token expires or the gateway shuts down, and clients must reconnect and authenticate again. Browser WebSocket clients cannot set an `Authorization` header; browser support is deferred until a separate cookie or ticket contract is approved. Do not work around this limitation with URL credentials. The current handler rejects every request with an `Origin` header; browser access requires a separately approved strict Origin allowlist.

## Connection and subscription lifecycle

1. The client establishes a secure WebSocket connection through the public TLS edge at `/ws` using the authentication contract above. The current runtime slice accepts valid text `ping` messages and returns a matching `pong`; subscribe and unsubscribe messages are not yet handled. Browser access is not supported until its credential flow and Origin allowlist are configured.
2. The client sends `subscribe` with stable internal asset IDs and an explicit quote currency. The server validates the request and responds with `subscribed` and an opaque subscription ID before sending quote updates.
3. The client sends `unsubscribe` with that subscription ID to end the subscription. Ping/pong is currently client-initiated only; periodic heartbeat timing and idle timeouts are not yet selected.
4. On disconnect, the client reconnects, obtains an authoritative snapshot through REST, then subscribes again. WebSocket delivery is incremental and is not a complete market-data history.

The schema currently caps one subscribe message at 100 distinct assets as a provisional safety limit. The owner should review this value before subscription support is implemented. Subscribe/unsubscribe handling, per-connection aggregate limits, rate limits, heartbeat/idle policy, bounded queues, and the production Origin allowlist remain future runtime work. Messages other than valid pings are currently closed with a policy-violation status; the endpoint does not publish quotes.