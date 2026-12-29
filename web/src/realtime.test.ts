import { describe, expect, it } from 'vitest';
import { parseLiveQuoteUpdate, reconnectDelayMilliseconds } from './realtime';

const assetID = '00000000-0000-4000-8000-000000000001';

function quote(overrides: Record<string, unknown> = {}) {
  return JSON.stringify({
    type: 'quote_update',
    asset_id: assetID,
    quote_currency: 'USD',
    price: '12345678901234567890.12345678',
    provider_id: 'demo.seed.v1',
    event_time: '2026-03-08T00:00:00Z',
    received_at: '2026-03-08T00:00:01Z',
    processed_at: '2026-03-08T00:00:02Z',
    is_stale: false,
    ...overrides,
  });
}

describe('realtime protocol adapter', () => {
  it('accepts a subscribed local synthetic quote as a decimal string', () => {
    expect(parseLiveQuoteUpdate(quote(), new Set([assetID]))).toEqual({
      assetId: assetID,
      price: '12345678901234567890.12345678',
      providerId: 'demo.seed.v1',
      eventTime: '2026-03-08T00:00:00Z',
      receivedAt: '2026-03-08T00:00:01Z',
      processedAt: '2026-03-08T00:00:02Z',
      isStale: false,
    });
  });

  it('rejects unknown assets, other providers, and malformed prices', () => {
    expect(parseLiveQuoteUpdate(quote(), new Set())).toBeNull();
    expect(
      parseLiveQuoteUpdate(
        quote({ provider_id: 'unapproved-provider' }),
        new Set([assetID]),
      ),
    ).toBeNull();
    expect(
      parseLiveQuoteUpdate(quote({ price: '1e9' }), new Set([assetID])),
    ).toBeNull();
    expect(parseLiveQuoteUpdate('{not-json', new Set([assetID]))).toBeNull();
  });

  it('uses capped jittered backoff and honors an API Retry-After floor', () => {
    expect(reconnectDelayMilliseconds(0, null, () => 0.5)).toBe(500);
    expect(reconnectDelayMilliseconds(40, null, () => 0.5)).toBe(15_000);
    expect(reconnectDelayMilliseconds(0, 60, () => 0.5)).toBe(62_500);
  });
});
