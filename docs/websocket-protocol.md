# WebSocket protocol

The initial message schema is `api/websocket/v1/messages.schema.json`. It defines client `subscribe`, `unsubscribe`, and `ping` messages, plus server `subscribed`, `quote_update`, `error`, and `pong` messages. Quote prices are non-negative decimal strings; quote updates retain provider identity, event/receive/process timestamps, and a stale-data flag.

## Authentication

Clients send the existing short-lived access JWT in the HTTP `Authorization: Bearer` header during the WSS handshake. The gateway validates its signature and claims using a public verification-key ring only; it must never receive the API signing key. Missing, invalid, or expired credentials are rejected before the connection is upgraded. Credentials must not be sent in a URL, query parameter, or WebSocket message.

The gateway does not read API-owned session data. A token revoked after issuance can therefore remain usable until its JWT expiry, at most 15 minutes after issuance. A connection must close no later than that expiry, and clients must reconnect and authenticate again. Browser WebSocket clients cannot set an `Authorization` header; browser support is deferred until a separate cookie or ticket contract is approved. Do not work around this limitation with URL credentials. Browser access also requires a strict configured Origin allowlist.

## Connection and subscription lifecycle

1. The client establishes a secure WebSocket connection through the public edge using the authentication contract above. Browser access is not supported until its credential flow and Origin allowlist are configured.
2. The client sends `subscribe` with stable internal asset IDs and an explicit quote currency. The server validates the request and responds with `subscribed` and an opaque subscription ID before sending quote updates.
3. The client sends `unsubscribe` with that subscription ID to end the subscription. `ping` receives a matching `pong`; heartbeat timing and idle timeouts are not yet selected.
4. On disconnect, the client reconnects, obtains an authoritative snapshot through REST, then subscribes again. WebSocket delivery is incremental and is not a complete market-data history.

The schema currently caps one subscribe message at 100 distinct assets as a provisional safety limit. The owner should review this value before a WebSocket server is implemented. Per-connection aggregate limits, rate limits, write deadlines, and the production Origin allowlist remain runtime decisions; no server or endpoint is implemented by this contract.