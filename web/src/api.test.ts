import { afterEach, describe, expect, it, vi } from 'vitest';
import { fetchMarketAssetDetail, fetchMarketSnapshot } from './api';
import type { MarketAsset } from './market';

const bitcoinId = '00000000-0000-4000-8000-000000000001';
const assets = [
  { id: bitcoinId, symbol: 'BTC', name: 'Bitcoin', asset_type: 'crypto' },
  {
    id: '00000000-0000-4000-8000-000000000002',
    symbol: 'ETH',
    name: 'Ethereum',
    asset_type: 'crypto',
  },
  {
    id: '00000000-0000-4000-8000-000000000003',
    symbol: 'SOL',
    name: 'Solana',
    asset_type: 'crypto',
  },
  {
    id: '00000000-0000-4000-8000-000000000004',
    symbol: 'ADA',
    name: 'Cardano',
    asset_type: 'crypto',
  },
];

function makeMover(
  asset: (typeof assets)[number],
  percentChange: string,
  providerID = 'demo.seed.v1',
): object {
  return {
    asset,
    quote_currency: 'USD',
    window: '1d',
    latest_close: '123.45000000',
    comparison_close: '120.00000000',
    percent_change: percentChange,
    provider_id: providerID,
    provider_asset_id: `${asset.symbol}-USD`,
    latest_candle_close_time: '2026-03-08T00:00:00Z',
    received_at: '2026-03-08T00:01:00Z',
    processed_at: '2026-03-08T00:02:00Z',
    freshness: 'fresh',
  };
}

function page<T>(items: readonly T[], key: 'assets' | 'movers' | 'candles') {
  return {
    [key]: items,
    total_count: items.length,
    limit: 100,
    offset: 0,
    is_stale_cache: false,
  };
}

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  });
}

afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe('market API adapter', () => {
  it('maps backend movers while keeping unquoted assets unavailable', async () => {
    const fetchMock = vi.fn(async (input: string | URL | Request) => {
      const url = new URL(String(input), 'http://localhost');
      if (url.pathname === '/api/v1/market/assets') {
        return jsonResponse(page(assets, 'assets'));
      }
      if (url.pathname === '/api/v1/market/overview') {
        return jsonResponse({
          quote_currency: 'USD',
          canonical_asset_count: 4,
          quoted_asset_count: 3,
          fresh_quote_count: 3,
          delayed_quote_count: 0,
          stale_quote_count: 0,
          unquoted_asset_count: 1,
          is_stale_cache: false,
        });
      }
      if (url.pathname === '/api/v1/market/movers') {
        const movers =
          url.searchParams.get('direction') === 'gainers'
            ? [makeMover(assets[0], '2.875000')]
            : [makeMover(assets[2], '-1.250000')];
        return jsonResponse(page(movers, 'movers'));
      }
      return jsonResponse({ error: { code: 'NOT_FOUND' } }, 404);
    });
    vi.stubGlobal('fetch', fetchMock);

    const snapshot = await fetchMarketSnapshot();
    expect(snapshot.assets).toHaveLength(4);
    expect(snapshot.assets[0]).toMatchObject({
      id: bitcoinId,
      priceUsd: '123.45000000',
      changePercent: '2.875000',
      providerId: 'demo.seed.v1',
      freshness: 'fresh',
    });
    expect(snapshot.assets[2].changePercent).toBe('-1.250000');
    expect(snapshot.assets[3]).toMatchObject({
      id: assets[3].id,
      priceUsd: null,
      changePercent: null,
      providerId: null,
    });
    expect(fetchMock).toHaveBeenCalledTimes(4);
  });

  it('refuses to display movers from providers without approval', async () => {
    const fetchMock = vi.fn(async (input: string | URL | Request) => {
      const url = new URL(String(input), 'http://localhost');
      if (url.pathname === '/api/v1/market/assets') {
        return jsonResponse(page(assets, 'assets'));
      }
      if (url.pathname === '/api/v1/market/overview') {
        return jsonResponse({
          quote_currency: 'USD',
          canonical_asset_count: assets.length,
          quoted_asset_count: 1,
          fresh_quote_count: 1,
          delayed_quote_count: 0,
          stale_quote_count: 0,
          unquoted_asset_count: assets.length - 1,
          is_stale_cache: false,
        });
      }
      if (url.pathname === '/api/v1/market/movers') {
        const movers =
          url.searchParams.get('direction') === 'gainers'
            ? [makeMover(assets[0], '1.000000', 'unapproved-provider')]
            : [];
        return jsonResponse(page(movers, 'movers'));
      }
      return jsonResponse({ error: { code: 'NOT_FOUND' } }, 404);
    });
    vi.stubGlobal('fetch', fetchMock);

    await expect(fetchMarketSnapshot()).rejects.toMatchObject({
      status: 403,
      code: 'UNAPPROVED_PROVIDER_SOURCE',
    });
  });

  it('keeps candle gaps and does not mix provider series', async () => {
    vi.useFakeTimers();
    vi.setSystemTime(new Date('2026-03-08T12:00:00Z'));
    const asset: MarketAsset = {
      id: bitcoinId,
      name: 'Bitcoin',
      symbol: 'BTC',
      priceUsd: '100.00',
      changePercent: '1.00',
      dailyHistory: [],
      providerId: 'demo.seed.v1',
      providerAssetId: 'BTC-USD-A',
    };
    const candles = [
      ['2026-03-01', '101.00', 'demo.seed.v1', 'BTC-USD-A'],
      ['2026-03-02', '102.00', 'demo.seed.v1', 'BTC-USD-A'],
      ['2026-03-03', '103.00', 'demo.seed.v1', 'BTC-USD-A'],
      ['2026-03-04', '999.00', 'other-provider', 'BTC-USD-B'],
      ['2026-03-05', '105.00', 'demo.seed.v1', 'BTC-USD-A'],
      ['2026-03-06', '106.00', 'demo.seed.v1', 'BTC-USD-A'],
      ['2026-03-07', '107.00', 'demo.seed.v1', 'BTC-USD-A'],
    ].map(([date, close, providerId, providerAssetId]) => ({
      asset_id: bitcoinId,
      quote_currency: 'USD',
      interval: '1d',
      close,
      open_time: `${date}T00:00:00Z`,
      close_time: `${date}T23:59:59Z`,
      provider_id: providerId,
      provider_asset_id: providerAssetId,
      received_at: `${date}T23:59:59Z`,
      processed_at: `${date}T23:59:59Z`,
      freshness: 'fresh',
    }));
    const fetchMock = vi.fn(async (input: string | URL | Request) => {
      const url = new URL(String(input), 'http://localhost');
      if (url.pathname === `/api/v1/market/assets/${bitcoinId}`) {
        return jsonResponse({ asset: assets[0], is_stale_cache: false });
      }
      if (url.pathname.endsWith('/quote')) {
        return jsonResponse({
          quote: {
            asset_id: bitcoinId,
            quote_currency: 'USD',
            price: '108.12345678',
            provider_id: 'demo.seed.v1',
            event_time: '2026-03-08T00:00:00Z',
            received_at: '2026-03-08T00:01:00Z',
            processed_at: '2026-03-08T00:02:00Z',
            freshness: 'fresh',
          },
          is_stale_cache: false,
        });
      }
      if (url.pathname.endsWith('/candles')) {
        return jsonResponse(page(candles, 'candles'));
      }
      return jsonResponse({ error: { code: 'NOT_FOUND' } }, 404);
    });
    vi.stubGlobal('fetch', fetchMock);

    const detail = await fetchMarketAssetDetail(asset);
    expect(detail.asset.priceUsd).toBe('108.12345678');
    expect(detail.asset.providerId).toBe('demo.seed.v1');
    expect(detail.asset.dailyHistory).toEqual([
      { label: '2026-03-01', close: '101.00' },
      { label: '2026-03-02', close: '102.00' },
      { label: '2026-03-03', close: '103.00' },
      { label: '2026-03-04', close: null },
      { label: '2026-03-05', close: '105.00' },
      { label: '2026-03-06', close: '106.00' },
      { label: '2026-03-07', close: '107.00' },
    ]);
  });

  it('returns stable API error metadata for an unavailable backend', async () => {
    vi.stubGlobal(
      'fetch',
      vi.fn(async () =>
        jsonResponse({ error: { code: 'SERVICE_UNAVAILABLE' } }, 503),
      ),
    );

    await expect(fetchMarketSnapshot()).rejects.toMatchObject({
      status: 503,
      code: 'SERVICE_UNAVAILABLE',
    });
  });
});
