# Market Data database migrations

Goose migrations for the Market Data-owned `market_db` belong here. The catalog migration owns canonical assets and provider-identity mappings; quote/candle observation persistence is deferred to Phase 7 ingestion.