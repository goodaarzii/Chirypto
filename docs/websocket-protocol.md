# WebSocket protocol

The initial message schema is `api/websocket/v1/messages.schema.json`. It defines client `subscribe`, `unsubscribe`, and `ping` messages, plus server `subscribed`, `quote_update`, `error`, and `pong` messages. Quote prices are non-negative decimal strings; quote updates retain provider identity, event/receive/process timestamps, and a stale-data flag.

## Connection and subscription lifecycle

1. The client establishes a secure WebSocket connection through the public edge. Authentication and the exact handshake mechanism remain to be designed before runtime implementation.
2. The client sends `subscribe` with stable internal asset IDs and an explicit quote currency. The server validates the request and responds with `subscribed` and an opaque subscription ID before sending quote updates.
3. The client sends `unsubscribe` with that subscription ID to end the subscription. `ping` receives a matching `pong`; heartbeat timing and idle timeouts are not yet selected.
4. On disconnect, the client reconnects, obtains an authoritative snapshot through REST, then subscribes again. WebSocket delivery is incremental and is not a complete market-data history.

The schema currently caps one subscribe message at 100 distinct assets as a provisional safety limit. The owner should review this value before a WebSocket server is implemented. Per-connection aggregate limits, authentication details, rate limits, and write deadlines also remain runtime decisions; no server or endpoint is implemented by this contract.