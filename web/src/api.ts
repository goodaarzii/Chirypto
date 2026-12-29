import type { DailyClose, MarketAsset } from './market';

export class APIRequestError extends Error {
  readonly status: number;
  readonly code: string;

  constructor(status: number, code: string) {
    super(`API request failed (${status}): ${code}`);
    this.name = 'APIRequestError';
    this.status = status;
    this.code = code;
  }
}

interface MarketAssetRecord {
  readonly id: string;
  readonly symbol: string;
  readonly name: string;
  readonly asset_type: string;
}

interface MarketAssetPage {
  readonly assets: readonly MarketAssetRecord[];
  readonly total_count: number;
  readonly limit: number;
  readonly offset: number;
  readonly is_stale_cache: boolean;
}

interface MarketOverview {
  readonly quote_currency: string;
  readonly canonical_asset_count: number;
  readonly quoted_asset_count: number;
  readonly fresh_quote_count: number;
  readonly delayed_quote_count: number;
  readonly stale_quote_count: number;
  readonly unquoted_asset_count: number;
  readonly is_stale_cache: boolean;
}

interface MarketMover {
  readonly asset: MarketAssetRecord;
  readonly quote_currency: string;
  readonly window: string;
  readonly latest_close: string;
  readonly comparison_close: string;
  readonly percent_change: string;
  readonly provider_id: string;
  readonly provider_asset_id: string;
  readonly latest_candle_close_time: string;
  readonly received_at: string;
  readonly processed_at: string;
  readonly freshness: 'fresh' | 'delayed' | 'stale';
}

interface MarketMoverPage {
  readonly movers: readonly MarketMover[];
  readonly total_count: number;
  readonly limit: number;
  readonly offset: number;
  readonly is_stale_cache: boolean;
}

interface MarketQuote {
  readonly asset_id: string;
  readonly quote_currency: string;
  readonly price: string;
  readonly provider_id: string;
  readonly event_time: string;
  readonly received_at: string;
  readonly processed_at: string;
  readonly freshness: 'fresh' | 'delayed' | 'stale';
}

interface MarketQuoteDetail {
  readonly quote: MarketQuote;
  readonly is_stale_cache: boolean;
}

interface MarketCandle {
  readonly asset_id: string;
  readonly quote_currency: string;
  readonly interval: string;
  readonly close: string;
  readonly open_time: string;
  readonly close_time: string;
  readonly provider_id: string;
  readonly provider_asset_id: string;
  readonly received_at: string;
  readonly processed_at: string;
  readonly freshness: 'fresh' | 'delayed' | 'stale';
}

interface MarketCandlePage {
  readonly candles: readonly MarketCandle[];
  readonly total_count: number;
  readonly limit: number;
  readonly offset: number;
  readonly is_stale_cache: boolean;
}

export const localSyntheticProviderID = 'demo.seed.v1';
const marketPageLimit = 100;
const maximumMarketOffset = 10_000;
const maximumMarketRecords = maximumMarketOffset + marketPageLimit;
const canonicalIDPattern =
  /^[0-9a-f]{8}-[0-9a-f]{4}-[1-8][0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/i;
const exactMarketDecimalPattern = /^(0|[1-9][0-9]*)(\.[0-9]+)?$/;
const moverPercentChangePattern = /^-?[0-9]+\.[0-9]{6}$/;

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value);
}

function isValidTimestamp(value: unknown): value is string {
  return (
    typeof value === 'string' &&
    value.endsWith('Z') &&
    value.length > 0 &&
    Number.isFinite(Date.parse(value))
  );
}

function isValidFreshness(
  value: unknown,
): value is 'fresh' | 'delayed' | 'stale' {
  return value === 'fresh' || value === 'delayed' || value === 'stale';
}

export interface MarketSnapshot {
  readonly assets: readonly MarketAsset[];
  readonly overview: MarketOverview;
  readonly retrievedAt: string;
}

export interface MarketAssetDetail {
  readonly asset: MarketAsset;
  readonly candles: readonly MarketCandle[];
  readonly isStaleCache: boolean;
}

async function fetchJSON<T>(path: string, signal?: AbortSignal): Promise<T> {
  const timeoutSignal = AbortSignal.timeout(10_000);
  const response = await fetch(path, {
    headers: { Accept: 'application/json' },
    credentials: 'same-origin',
    signal: signal ? AbortSignal.any([signal, timeoutSignal]) : timeoutSignal,
  });
  if (!response.ok) {
    const body = (await response.json().catch(() => null)) as {
      error?: { code?: string };
    } | null;
    throw new APIRequestError(
      response.status,
      body?.error?.code ?? 'REQUEST_FAILED',
    );
  }
  return (await response.json()) as T;
}

async function getAllAssets(signal?: AbortSignal): Promise<{
  assets: MarketAssetRecord[];
  isStaleCache: boolean;
}> {
  const assets: MarketAssetRecord[] = [];
  const assetIDs = new Set<string>();
  let totalCount: number;
  let expectedTotal: number | null = null;
  let offset = 0;
  let isStaleCache = false;

  do {
    const page = await fetchJSON<MarketAssetPage>(
      `/api/v1/market/assets?limit=100&offset=${offset}`,
      signal,
    );
    if (
      !isRecord(page) ||
      !Array.isArray(page.assets) ||
      !Number.isSafeInteger(page.total_count) ||
      !Number.isSafeInteger(page.limit) ||
      !Number.isSafeInteger(page.offset) ||
      typeof page.is_stale_cache !== 'boolean' ||
      page.offset !== offset ||
      page.limit !== marketPageLimit ||
      page.assets.length > page.limit ||
      page.total_count > maximumMarketRecords ||
      page.total_count < page.assets.length ||
      (expectedTotal !== null && page.total_count !== expectedTotal) ||
      (page.assets.length === 0 && offset < page.total_count)
    ) {
      throw new APIRequestError(502, 'INVALID_MARKET_ASSET_PAGE');
    }
    for (const asset of page.assets) {
      if (
        !isRecord(asset) ||
        typeof asset.id !== 'string' ||
        !canonicalIDPattern.test(asset.id) ||
        typeof asset.name !== 'string' ||
        asset.name.length > 128 ||
        typeof asset.symbol !== 'string' ||
        asset.symbol.length > 16 ||
        !/^[A-Z0-9._-]+$/.test(asset.symbol) ||
        asset.asset_type !== 'crypto' ||
        asset.name.trim() === '' ||
        asset.symbol.trim() === '' ||
        assetIDs.has(asset.id)
      ) {
        throw new APIRequestError(502, 'INVALID_MARKET_ASSET');
      }
      assetIDs.add(asset.id);
    }
    assets.push(...page.assets);
    totalCount = page.total_count;
    expectedTotal = page.total_count;
    isStaleCache ||= page.is_stale_cache;
    offset += page.assets.length;
  } while (offset < totalCount);

  return { assets, isStaleCache };
}

async function getAllMovers(
  direction: 'gainers' | 'losers',
  signal?: AbortSignal,
): Promise<{ movers: MarketMover[]; isStaleCache: boolean }> {
  const movers: MarketMover[] = [];
  let totalCount: number;
  let expectedTotal: number | null = null;
  let offset = 0;
  let isStaleCache = false;

  do {
    const page = await fetchJSON<MarketMoverPage>(
      `/api/v1/market/movers?direction=${direction}&window=1d&quote_currency=USD&limit=100&offset=${offset}`,
      signal,
    );
    if (
      !isRecord(page) ||
      !Array.isArray(page.movers) ||
      !Number.isSafeInteger(page.total_count) ||
      !Number.isSafeInteger(page.limit) ||
      !Number.isSafeInteger(page.offset) ||
      typeof page.is_stale_cache !== 'boolean' ||
      page.offset !== offset ||
      page.limit !== marketPageLimit ||
      page.movers.length > page.limit ||
      page.total_count > maximumMarketRecords ||
      page.total_count < page.movers.length ||
      (expectedTotal !== null && page.total_count !== expectedTotal) ||
      (page.movers.length === 0 && offset < page.total_count)
    ) {
      throw new APIRequestError(502, 'INVALID_MARKET_MOVER_PAGE');
    }
    movers.push(...page.movers);
    totalCount = page.total_count;
    expectedTotal = page.total_count;
    isStaleCache ||= page.is_stale_cache;
    offset += page.movers.length;
  } while (offset < totalCount);

  return { movers, isStaleCache };
}

function fromMover(mover: MarketMover, isStaleCache: boolean): MarketAsset {
  if (
    !isRecord(mover) ||
    !isRecord(mover.asset) ||
    typeof mover.asset.id !== 'string' ||
    typeof mover.asset.name !== 'string' ||
    mover.asset.name.trim() === '' ||
    typeof mover.asset.symbol !== 'string' ||
    mover.asset.symbol.trim() === '' ||
    typeof mover.provider_id !== 'string'
  ) {
    throw new APIRequestError(502, 'INVALID_MARKET_MOVER');
  }
  if (mover.provider_id !== localSyntheticProviderID) {
    throw new APIRequestError(403, 'UNAPPROVED_PROVIDER_SOURCE');
  }
  if (
    typeof mover.latest_close !== 'string' ||
    mover.latest_close.length > 128 ||
    typeof mover.percent_change !== 'string' ||
    mover.percent_change.length > 128 ||
    typeof mover.provider_asset_id !== 'string' ||
    mover.provider_asset_id.length > 128 ||
    mover.provider_asset_id.length === 0 ||
    typeof mover.quote_currency !== 'string' ||
    typeof mover.window !== 'string' ||
    typeof mover.latest_candle_close_time !== 'string' ||
    typeof mover.received_at !== 'string' ||
    typeof mover.processed_at !== 'string' ||
    typeof mover.freshness !== 'string' ||
    !canonicalIDPattern.test(mover.asset.id) ||
    !exactMarketDecimalPattern.test(mover.latest_close) ||
    !moverPercentChangePattern.test(mover.percent_change) ||
    !mover.provider_asset_id ||
    mover.quote_currency !== 'USD' ||
    mover.window !== '1d' ||
    !isValidTimestamp(mover.latest_candle_close_time) ||
    !isValidTimestamp(mover.received_at) ||
    !isValidTimestamp(mover.processed_at) ||
    !isValidFreshness(mover.freshness)
  ) {
    throw new APIRequestError(502, 'INVALID_MARKET_MOVER');
  }
  return {
    id: mover.asset.id,
    name: mover.asset.name,
    symbol: mover.asset.symbol,
    priceUsd: mover.latest_close,
    changePercent: mover.percent_change,
    dailyHistory: [],
    providerId: mover.provider_id,
    providerAssetId: mover.provider_asset_id,
    sourceKey: `${mover.asset.id}:${mover.provider_id}:${mover.provider_asset_id}`,
    eventTime: mover.latest_candle_close_time,
    receivedAt: mover.received_at,
    processedAt: mover.processed_at,
    freshness: mover.freshness,
    isStaleCache,
  };
}

export async function fetchMarketSnapshot(
  signal?: AbortSignal,
): Promise<MarketSnapshot> {
  const [assetPage, gainers, losers, overview] = await Promise.all([
    getAllAssets(signal),
    getAllMovers('gainers', signal),
    getAllMovers('losers', signal),
    fetchJSON<MarketOverview>(
      '/api/v1/market/overview?quote_currency=USD',
      signal,
    ),
  ]);
  if (
    !isRecord(overview) ||
    overview.quote_currency !== 'USD' ||
    typeof overview.is_stale_cache !== 'boolean' ||
    !Number.isSafeInteger(overview.canonical_asset_count) ||
    !Number.isSafeInteger(overview.quoted_asset_count) ||
    !Number.isSafeInteger(overview.fresh_quote_count) ||
    !Number.isSafeInteger(overview.delayed_quote_count) ||
    !Number.isSafeInteger(overview.stale_quote_count) ||
    !Number.isSafeInteger(overview.unquoted_asset_count) ||
    overview.canonical_asset_count !== assetPage.assets.length ||
    overview.canonical_asset_count < 0 ||
    overview.quoted_asset_count < 0 ||
    overview.fresh_quote_count < 0 ||
    overview.delayed_quote_count < 0 ||
    overview.stale_quote_count < 0 ||
    overview.unquoted_asset_count < 0 ||
    overview.quoted_asset_count > overview.canonical_asset_count ||
    overview.unquoted_asset_count > overview.canonical_asset_count ||
    overview.fresh_quote_count > overview.quoted_asset_count ||
    overview.delayed_quote_count > overview.quoted_asset_count ||
    overview.stale_quote_count > overview.quoted_asset_count
  ) {
    throw new APIRequestError(502, 'INVALID_MARKET_OVERVIEW');
  }
  const movers = [...gainers.movers, ...losers.movers];
  const moversByAsset = new Map<string, MarketMover[]>();
  const moverSources = new Set<string>();
  const canonicalAssetIDs = new Set(assetPage.assets.map((asset) => asset.id));
  for (const mover of movers) {
    if (
      !isRecord(mover) ||
      !isRecord(mover.asset) ||
      typeof mover.asset.id !== 'string' ||
      typeof mover.provider_id !== 'string' ||
      typeof mover.provider_asset_id !== 'string'
    ) {
      throw new APIRequestError(502, 'INVALID_MARKET_MOVER');
    }
    if (!canonicalAssetIDs.has(mover.asset.id)) {
      throw new APIRequestError(502, 'ORPHAN_MARKET_MOVER');
    }
    const canonicalAsset = assetPage.assets.find(
      (asset) => asset.id === mover.asset.id,
    );
    if (
      !canonicalAsset ||
      mover.asset.name !== canonicalAsset.name ||
      mover.asset.symbol !== canonicalAsset.symbol
    ) {
      throw new APIRequestError(502, 'MARKET_MOVER_ASSET_MISMATCH');
    }
    const sourceKey = `${mover.asset.id}:${mover.provider_id}:${mover.provider_asset_id}`;
    if (moverSources.has(sourceKey)) {
      throw new APIRequestError(502, 'DUPLICATE_MARKET_MOVER_SOURCE');
    }
    moverSources.add(sourceKey);
    const list = moversByAsset.get(mover.asset.id) ?? [];
    list.push(mover);
    moversByAsset.set(mover.asset.id, list);
  }
  const assets: MarketAsset[] = [];
  for (const asset of assetPage.assets) {
    const assetMovers = moversByAsset.get(asset.id);
    if (assetMovers?.length) {
      if (assetMovers.length > 1) {
        throw new APIRequestError(502, 'AMBIGUOUS_MARKET_PROVIDER_MAPPING');
      }
      for (const mover of assetMovers) {
        assets.push(
          fromMover(mover, gainers.isStaleCache || losers.isStaleCache),
        );
      }
    } else {
      assets.push({
        id: asset.id,
        name: asset.name,
        symbol: asset.symbol,
        priceUsd: null,
        changePercent: null,
        dailyHistory: [],
        providerId: null,
        providerAssetId: null,
        isStaleCache: assetPage.isStaleCache,
      });
    }
  }
  return {
    assets,
    overview,
    retrievedAt: new Date().toISOString(),
  };
}

function formatUTCDate(date: Date): string {
  return date.toISOString().replace(/\.\d{3}Z$/, 'Z');
}

function dailyHistoryFromCandles(
  candles: readonly MarketCandle[],
): DailyClose[] {
  if (candles.length === 0) return [];
  if (candles.length > marketPageLimit) {
    throw new APIRequestError(502, 'TOO_MANY_MARKET_CANDLES');
  }
  const ordered = [...candles].sort((left, right) =>
    left.open_time.localeCompare(right.open_time),
  );
  const closesByDate = new Map<string, string>();
  for (const candle of ordered) {
    const date = candle.open_time.slice(0, 10);
    if (closesByDate.has(date)) {
      throw new APIRequestError(502, 'DUPLICATE_DAILY_CANDLE');
    }
    closesByDate.set(date, candle.close);
  }

  const firstDate = new Date(`${ordered[0].open_time.slice(0, 10)}T00:00:00Z`);
  const lastDate = new Date(
    `${ordered[ordered.length - 1].open_time.slice(0, 10)}T00:00:00Z`,
  );
  if (
    Number.isNaN(firstDate.getTime()) ||
    Number.isNaN(lastDate.getTime()) ||
    lastDate.getTime() < firstDate.getTime() ||
    lastDate.getTime() - firstDate.getTime() > 365 * 24 * 60 * 60 * 1000
  ) {
    throw new APIRequestError(502, 'INVALID_CANDLE_TIME');
  }

  const history: DailyClose[] = [];
  for (
    let time = firstDate.getTime();
    time <= lastDate.getTime();
    time += 24 * 60 * 60 * 1000
  ) {
    const date = new Date(time).toISOString().slice(0, 10);
    history.push({ label: date, close: closesByDate.get(date) ?? null });
  }
  return history;
}

export async function fetchMarketAssetDetail(
  asset: MarketAsset,
  signal?: AbortSignal,
): Promise<MarketAssetDetail> {
  const now = new Date();
  const endTime = new Date(
    Date.UTC(now.getUTCFullYear(), now.getUTCMonth(), now.getUTCDate() + 1),
  );
  const startTime = new Date(endTime.getTime() - 30 * 24 * 60 * 60 * 1000);
  const query = new URLSearchParams({
    quote_currency: 'USD',
    interval: '1d',
    start_time: formatUTCDate(startTime),
    end_time: formatUTCDate(endTime),
    limit: '100',
    offset: '0',
  });
  const assetPath = `/api/v1/market/assets/${encodeURIComponent(asset.id)}`;
  const [detail, quote, candles] = await Promise.all([
    fetchJSON<{ asset: MarketAssetRecord; is_stale_cache: boolean }>(
      assetPath,
      signal,
    ),
    fetchJSON<MarketQuoteDetail>(
      `${assetPath}/quote?quote_currency=USD`,
      signal,
    ).catch((error: unknown) => {
      if (error instanceof APIRequestError && error.status === 404) return null;
      throw error;
    }),
    fetchJSON<MarketCandlePage>(`${assetPath}/candles?${query}`, signal),
  ]);
  if (
    !isRecord(detail) ||
    !isRecord(detail.asset) ||
    detail.asset.id !== asset.id ||
    typeof detail.asset.name !== 'string' ||
    typeof detail.asset.symbol !== 'string' ||
    detail.asset.name.trim() === '' ||
    detail.asset.symbol.trim() === '' ||
    typeof detail.is_stale_cache !== 'boolean'
  ) {
    throw new APIRequestError(502, 'INVALID_MARKET_ASSET_DETAIL');
  }
  if (
    !isRecord(candles) ||
    !Array.isArray(candles.candles) ||
    candles.offset !== 0 ||
    candles.limit !== marketPageLimit ||
    !Number.isSafeInteger(candles.total_count) ||
    candles.total_count < 0 ||
    candles.total_count > marketPageLimit ||
    candles.total_count !== candles.candles.length ||
    candles.candles.length > marketPageLimit ||
    typeof candles.is_stale_cache !== 'boolean'
  ) {
    throw new APIRequestError(502, 'INVALID_MARKET_CANDLE_PAGE');
  }
  for (const candle of candles.candles) {
    if (
      !isRecord(candle) ||
      candle.asset_id !== asset.id ||
      candle.quote_currency !== 'USD' ||
      candle.interval !== '1d' ||
      typeof candle.close !== 'string' ||
      candle.close.length > 128 ||
      !exactMarketDecimalPattern.test(candle.close) ||
      typeof candle.provider_id !== 'string' ||
      candle.provider_id.length === 0 ||
      typeof candle.provider_asset_id !== 'string' ||
      candle.provider_asset_id.length === 0 ||
      !isValidTimestamp(candle.open_time) ||
      !isValidTimestamp(candle.close_time) ||
      !isValidTimestamp(candle.received_at) ||
      !isValidTimestamp(candle.processed_at) ||
      typeof candle.freshness !== 'string' ||
      !isValidFreshness(candle.freshness) ||
      Date.parse(candle.open_time) < startTime.getTime() ||
      Date.parse(candle.open_time) >= endTime.getTime()
    ) {
      throw new APIRequestError(502, 'INVALID_MARKET_CANDLE');
    }
  }
  if (
    quote !== null &&
    (!isRecord(quote) ||
      !isRecord(quote.quote) ||
      typeof quote.is_stale_cache !== 'boolean')
  ) {
    throw new APIRequestError(502, 'INVALID_MARKET_QUOTE');
  }
  const quoteRecord = quote?.quote;
  if (
    quoteRecord &&
    (typeof quoteRecord.asset_id !== 'string' ||
      typeof quoteRecord.quote_currency !== 'string' ||
      typeof quoteRecord.price !== 'string' ||
      quoteRecord.price.length > 128 ||
      typeof quoteRecord.provider_id !== 'string' ||
      typeof quoteRecord.event_time !== 'string' ||
      typeof quoteRecord.received_at !== 'string' ||
      typeof quoteRecord.processed_at !== 'string' ||
      typeof quoteRecord.freshness !== 'string' ||
      quoteRecord.asset_id !== asset.id ||
      quoteRecord.quote_currency !== 'USD' ||
      quoteRecord.price.length > 128 ||
      !exactMarketDecimalPattern.test(quoteRecord.price) ||
      !isValidTimestamp(quoteRecord.event_time) ||
      !isValidTimestamp(quoteRecord.received_at) ||
      !isValidTimestamp(quoteRecord.processed_at) ||
      !isValidFreshness(quoteRecord.freshness) ||
      typeof quote?.is_stale_cache !== 'boolean')
  ) {
    throw new APIRequestError(502, 'INVALID_MARKET_QUOTE');
  }
  if (quoteRecord && quoteRecord.provider_id !== localSyntheticProviderID) {
    throw new APIRequestError(403, 'UNAPPROVED_PROVIDER_SOURCE');
  }
  if (
    quoteRecord &&
    asset.providerId &&
    quoteRecord.provider_id !== asset.providerId
  ) {
    throw new APIRequestError(502, 'MARKET_PROVIDER_SOURCE_MISMATCH');
  }
  const fallbackProviderId =
    asset.providerId === localSyntheticProviderID
      ? asset.providerId
      : [...candles.candles]
          .filter((candle) => candle.provider_id === localSyntheticProviderID)
          .sort((left, right) =>
            right.processed_at.localeCompare(left.processed_at),
          )
          .at(0)?.provider_id;
  const providerId = quoteRecord?.provider_id ?? fallbackProviderId ?? null;
  const latestProviderCandle = [...candles.candles]
    .filter((candle) => candle.provider_id === providerId)
    .sort((left, right) => right.processed_at.localeCompare(left.processed_at))
    .at(0);
  const providerAssetId =
    asset.providerId === providerId && asset.providerAssetId
      ? asset.providerAssetId
      : (latestProviderCandle?.provider_asset_id ?? null);
  const matchingCandles = providerId
    ? candles.candles.filter(
        (candle) =>
          candle.provider_id === providerId &&
          candle.provider_asset_id === providerAssetId,
      )
    : [];
  const latestCandle = [...matchingCandles]
    .sort((left, right) => right.processed_at.localeCompare(left.processed_at))
    .at(0);
  const dailyHistory = dailyHistoryFromCandles(matchingCandles);
  const resolvedAsset: MarketAsset = {
    ...asset,
    name: detail.asset.name,
    symbol: detail.asset.symbol,
    priceUsd: quoteRecord?.price ?? asset.priceUsd,
    dailyHistory,
    providerId,
    providerAssetId: latestCandle?.provider_asset_id ?? providerAssetId,
    sourceKey:
      providerId && latestCandle
        ? `${asset.id}:${providerId}:${latestCandle.provider_asset_id}`
        : asset.sourceKey,
    eventTime: quoteRecord?.event_time ?? asset.eventTime ?? null,
    receivedAt: quoteRecord?.received_at ?? asset.receivedAt ?? null,
    processedAt: quoteRecord?.processed_at ?? asset.processedAt ?? null,
    freshness: quoteRecord?.freshness ?? asset.freshness ?? null,
    isStaleCache:
      detail.is_stale_cache || candles.is_stale_cache || quote?.is_stale_cache,
  };
  return {
    asset: resolvedAsset,
    candles: candles.candles,
    isStaleCache:
      detail.is_stale_cache ||
      candles.is_stale_cache ||
      Boolean(quote?.is_stale_cache),
  };
}
