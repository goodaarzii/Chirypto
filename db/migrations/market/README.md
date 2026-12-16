# Market Data database migrations

Goose migrations for the Market Data-owned `market_db` belong here. The catalog migration owns canonical assets and provider-identity mappings. Phase 7 migrations persist latest quote snapshots transactionally with outbox events; later migrations add delivery leases and bounded retry scheduling for the JetStream relay. Candle persistence remains future work.