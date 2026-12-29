export interface DailyClose {
  readonly label: string;
  readonly close: string | null;
}

export interface MarketAsset {
  readonly id: string;
  readonly name: string;
  readonly symbol: string;
  readonly priceUsd: string | null;
  readonly changePercent: string | null;
  readonly dailyHistory: readonly DailyClose[];
  readonly providerId?: string | null;
  readonly providerAssetId?: string | null;
  readonly sourceKey?: string;
  readonly eventTime?: string | null;
  readonly receivedAt?: string | null;
  readonly processedAt?: string | null;
  readonly freshness?: 'fresh' | 'delayed' | 'stale' | null;
  readonly isStaleCache?: boolean;
  readonly liveStale?: boolean;
}

interface DecimalParts {
  readonly negative: boolean;
  readonly integer: string;
  readonly fraction: string;
}

function parseDecimalParts(value: string): DecimalParts | null {
  const match = value.match(/^([+-]?)(\d+)(?:\.(\d+))?$/);
  if (!match) return null;
  const integer = match[2].replace(/^0+(?=\d)/, '');
  const fraction = match[3] ?? '';
  const isZero =
    /^0+$/.test(integer) && (fraction === '' || /^0+$/.test(fraction));
  return {
    negative: match[1] === '-' && !isZero,
    integer,
    fraction,
  };
}

function scaledDecimal(parts: DecimalParts, scale: number): bigint {
  const fraction = parts.fraction.padEnd(scale, '0');
  const magnitude = BigInt(`${parts.integer}${fraction}` || '0');
  return parts.negative ? -magnitude : magnitude;
}

export function compareDecimalStrings(
  left: string,
  right: string,
): number | null {
  const leftParts = parseDecimalParts(left);
  const rightParts = parseDecimalParts(right);
  if (!leftParts || !rightParts) return null;
  const scale = Math.max(leftParts.fraction.length, rightParts.fraction.length);
  const leftValue = scaledDecimal(leftParts, scale);
  const rightValue = scaledDecimal(rightParts, scale);
  return leftValue < rightValue ? -1 : leftValue > rightValue ? 1 : 0;
}

export function formatDecimalString(
  value: string,
  fractionDigits: number,
): string | null {
  const parts = parseDecimalParts(value);
  if (
    !parts ||
    !Number.isInteger(fractionDigits) ||
    fractionDigits < 0 ||
    fractionDigits > 18
  ) {
    return null;
  }
  const digits = parts.fraction.padEnd(fractionDigits + 1, '0');
  const roundedFraction = digits.slice(0, fractionDigits);
  let scaled =
    BigInt(parts.integer) * 10n ** BigInt(fractionDigits) +
    BigInt(roundedFraction || '0');
  if (digits[fractionDigits] >= '5') scaled += 1n;
  if (scaled === 0n)
    return fractionDigits === 0 ? '0' : `0.${'0'.repeat(fractionDigits)}`;
  const sign = parts.negative ? '-' : '';
  if (fractionDigits === 0) return `${sign}${scaled}`;
  const divisor = 10n ** BigInt(fractionDigits);
  const integer = scaled / divisor;
  const fraction = (scaled % divisor).toString().padStart(fractionDigits, '0');
  return `${sign}${integer}.${fraction}`;
}

export const marketAssets = [
  {
    id: 'bitcoin',
    name: 'Bitcoin',
    symbol: 'BTC',
    priceUsd: '68240.18',
    changePercent: '1.35',
    dailyHistory: [
      { label: '−6', close: '63700.00' },
      { label: '−5', close: '64200.00' },
      { label: '−4', close: '64980.00' },
      { label: '−3', close: '64750.00' },
      { label: '−2', close: '66200.00' },
      { label: '−1', close: '67330.00' },
      { label: 'sample', close: '68240.18' },
    ],
  },
  {
    id: 'ethereum',
    name: 'Ethereum',
    symbol: 'ETH',
    priceUsd: '3521.76',
    changePercent: '1.67',
    dailyHistory: [
      { label: '−6', close: '3310.00' },
      { label: '−5', close: '3368.00' },
      { label: '−4', close: '3342.00' },
      { label: '−3', close: '3410.00' },
      { label: '−2', close: '3388.00' },
      { label: '−1', close: '3464.00' },
      { label: 'sample', close: '3521.76' },
    ],
  },
  {
    id: 'solana',
    name: 'Solana',
    symbol: 'SOL',
    priceUsd: '151.72',
    changePercent: '2.58',
    dailyHistory: [
      { label: '−6', close: '132.10' },
      { label: '−5', close: '135.80' },
      { label: '−4', close: '139.40' },
      { label: '−3', close: '137.60' },
      { label: '−2', close: '144.20' },
      { label: '−1', close: '147.90' },
      { label: 'sample', close: '151.72' },
    ],
  },
  {
    id: 'xrp',
    name: 'XRP',
    symbol: 'XRP',
    priceUsd: '0.62',
    changePercent: '-1.59',
    dailyHistory: [
      { label: '−6', close: '0.65' },
      { label: '−5', close: '0.64' },
      { label: '−4', close: '0.66' },
      { label: '−3', close: '0.63' },
      { label: '−2', close: '0.64' },
      { label: '−1', close: '0.63' },
      { label: 'sample', close: '0.62' },
    ],
  },
  {
    id: 'cardano',
    name: 'Cardano',
    symbol: 'ADA',
    priceUsd: '0.45',
    changePercent: '-2.17',
    dailyHistory: [
      { label: '−6', close: '0.49' },
      { label: '−5', close: '0.48' },
      { label: '−4', close: '0.50' },
      { label: '−3', close: '0.47' },
      { label: '−2', close: '0.48' },
      { label: '−1', close: '0.46' },
      { label: 'sample', close: '0.45' },
    ],
  },
  {
    id: 'dogecoin',
    name: 'Dogecoin',
    symbol: 'DOGE',
    priceUsd: '0.16',
    changePercent: '6.67',
    dailyHistory: [
      { label: '−6', close: '0.14' },
      { label: '−5', close: '0.15' },
      { label: '−4', close: '0.14' },
      { label: '−3', close: '0.15' },
      { label: '−2', close: '0.15' },
      { label: '−1', close: '0.15' },
      { label: 'sample', close: '0.16' },
    ],
  },
  {
    id: 'avalanche',
    name: 'Avalanche',
    symbol: 'AVAX',
    priceUsd: '35.10',
    changePercent: '1.15',
    dailyHistory: [
      { label: '−6', close: '33.20' },
      { label: '−5', close: '33.80' },
      { label: '−4', close: '34.10' },
      { label: '−3', close: '33.90' },
      { label: '−2', close: '34.40' },
      { label: '−1', close: '34.70' },
      { label: 'sample', close: '35.10' },
    ],
  },
  {
    id: 'chainlink',
    name: 'Chainlink',
    symbol: 'LINK',
    priceUsd: '18.42',
    changePercent: '1.26',
    dailyHistory: [
      { label: '−6', close: '17.82' },
      { label: '−5', close: '18.05' },
      { label: '−4', close: null },
      { label: '−3', close: '18.11' },
      { label: '−2', close: '18.21' },
      { label: '−1', close: '18.19' },
      { label: 'sample', close: '18.42' },
    ],
  },
  {
    id: 'polkadot',
    name: 'Polkadot',
    symbol: 'DOT',
    priceUsd: '7.24',
    changePercent: '0.56',
    dailyHistory: [
      { label: '−6', close: '7.08' },
      { label: '−5', close: '7.12' },
      { label: '−4', close: '7.10' },
      { label: '−3', close: '7.18' },
      { label: '−2', close: '7.16' },
      { label: '−1', close: '7.20' },
      { label: 'sample', close: '7.24' },
    ],
  },
  {
    id: 'litecoin',
    name: 'Litecoin',
    symbol: 'LTC',
    priceUsd: '82.96',
    changePercent: '-2.17',
    dailyHistory: [
      { label: '−6', close: '91.20' },
      { label: '−5', close: '89.60' },
      { label: '−4', close: '90.10' },
      { label: '−3', close: '87.70' },
      { label: '−2', close: '86.40' },
      { label: '−1', close: '84.80' },
      { label: 'sample', close: '82.96' },
    ],
  },
  {
    id: 'uniswap',
    name: 'Uniswap',
    symbol: 'UNI',
    priceUsd: '9.84',
    changePercent: '1.44',
    dailyHistory: [
      { label: '−6', close: '9.12' },
      { label: '−5', close: '9.28' },
      { label: '−4', close: '9.20' },
      { label: '−3', close: '9.46' },
      { label: '−2', close: '9.55' },
      { label: '−1', close: '9.70' },
      { label: 'sample', close: '9.84' },
    ],
  },
  {
    id: 'cosmos',
    name: 'Cosmos',
    symbol: 'ATOM',
    priceUsd: '8.44',
    changePercent: '-0.24',
    dailyHistory: [
      { label: '−6', close: '8.58' },
      { label: '−5', close: '8.62' },
      { label: '−4', close: '8.50' },
      { label: '−3', close: '8.48' },
      { label: '−2', close: '8.52' },
      { label: '−1', close: '8.46' },
      { label: 'sample', close: '8.44' },
    ],
  },
] satisfies readonly MarketAsset[];

export interface MarketDataProvider {
  readonly assets: readonly MarketAsset[];
}

export const demoMarketDataProvider: MarketDataProvider = {
  assets: marketAssets,
};

export interface MovementSummary {
  readonly assets: number;
  readonly gainers: number;
  readonly losers: number;
  readonly unchanged: number;
  readonly unavailable: number;
}

export type AssetSortField = 'name' | 'priceUsd' | 'changePercent';
export type SortDirection = 'ascending' | 'descending';
export type AssetMovementFilter =
  'all' | 'gainers' | 'losers' | 'unchanged' | 'unavailable';

export function filterAssets(
  assets: readonly MarketAsset[],
  query: string,
): readonly MarketAsset[] {
  const search = query.trim().toLocaleLowerCase();
  if (!search) return assets;

  return assets.filter(
    (asset) =>
      asset.name.toLocaleLowerCase().includes(search) ||
      asset.symbol.toLocaleLowerCase().includes(search),
  );
}

export function filterAssetsByMovement(
  assets: readonly MarketAsset[],
  movement: AssetMovementFilter,
): readonly MarketAsset[] {
  if (movement === 'all') return assets;
  return assets.filter((asset) => {
    const change =
      asset.changePercent === null
        ? null
        : compareDecimalStrings(asset.changePercent, '0');
    if (movement === 'unavailable') return change === null;
    if (change === null) return false;
    if (movement === 'gainers') return change > 0;
    if (movement === 'losers') return change < 0;
    return change === 0;
  });
}

export function sortAssets(
  assets: readonly MarketAsset[],
  field: AssetSortField,
  direction: SortDirection,
): readonly MarketAsset[] {
  const directionMultiplier = direction === 'ascending' ? 1 : -1;

  return [...assets].sort((left, right) => {
    if (field === 'name') {
      return left.name.localeCompare(right.name) * directionMultiplier;
    }
    const leftValue = left[field];
    const rightValue = right[field];
    const comparison =
      leftValue === null || rightValue === null
        ? null
        : compareDecimalStrings(leftValue, rightValue);
    if (comparison === null) {
      const leftAvailable =
        leftValue !== null && compareDecimalStrings(leftValue, '0') !== null;
      const rightAvailable =
        rightValue !== null && compareDecimalStrings(rightValue, '0') !== null;
      if (!leftAvailable) return rightAvailable ? 1 : 0;
      if (!rightAvailable) return -1;
      return 0;
    }
    return comparison * directionMultiplier;
  });
}

export interface PaginatedAssets {
  readonly items: readonly MarketAsset[];
  readonly currentPage: number;
  readonly pageCount: number;
  readonly startIndex: number;
  readonly endIndex: number;
}

export function paginateAssets(
  assets: readonly MarketAsset[],
  page: number,
  pageSize: number,
): PaginatedAssets {
  const safePageSize = Number.isFinite(pageSize)
    ? Math.max(1, Math.floor(pageSize))
    : 1;
  const pageCount = Math.max(1, Math.ceil(assets.length / safePageSize));
  const requestedPage = Number.isFinite(page) ? Math.floor(page) : 1;
  const currentPage = Math.min(pageCount, Math.max(1, requestedPage));
  const startIndex = (currentPage - 1) * safePageSize;
  const endIndex = Math.min(startIndex + safePageSize, assets.length);

  return {
    items: assets.slice(startIndex, endIndex),
    currentPage,
    pageCount,
    startIndex,
    endIndex,
  };
}

export function summarizeDailyMovement(
  assets: readonly MarketAsset[],
): MovementSummary {
  return assets.reduce<{
    assets: number;
    gainers: number;
    losers: number;
    unchanged: number;
    unavailable: number;
  }>(
    (summary, asset) => {
      const change =
        asset.changePercent === null
          ? null
          : compareDecimalStrings(asset.changePercent, '0');
      if (change === null) summary.unavailable += 1;
      else if (change > 0) summary.gainers += 1;
      else if (change < 0) summary.losers += 1;
      else summary.unchanged += 1;
      summary.assets += 1;
      return summary;
    },
    { assets: 0, gainers: 0, losers: 0, unchanged: 0, unavailable: 0 },
  );
}

export interface ChartPoint {
  readonly index: number;
  readonly x: number;
  readonly y: number;
}

export function buildChartPoints(
  values: readonly (string | null)[],
  width: number,
  height: number,
): readonly (ChartPoint | null)[] {
  const parts = values.map((value) =>
    value === null ? null : parseDecimalParts(value),
  );
  const scale = Math.max(
    0,
    ...parts.map((value) => value?.fraction.length ?? 0),
  );
  const parsed = parts.map((value) =>
    value === null ? null : value ? scaledDecimal(value, scale) : null,
  );
  const available = parsed.filter((value): value is bigint => value !== null);
  if (available.length === 0) return values.map(() => null);

  const minimum = available.reduce((lowest, value) =>
    value < lowest ? value : lowest,
  );
  const maximum = available.reduce((highest, value) =>
    value > highest ? value : highest,
  );
  const range = maximum - minimum;

  return parsed.map((value, index) => {
    if (value === null) return null;
    const x =
      values.length < 2 ? width / 2 : (width * index) / (values.length - 1);
    const normalized =
      range === 0n
        ? 0.5
        : Number(((value - minimum) * 1_000_000n) / range) / 1_000_000;
    const y = range === 0n ? height / 2 : height - normalized * height;
    return { index, x, y };
  });
}

export function buildChartSegments(
  points: readonly (ChartPoint | null)[],
): readonly string[] {
  const segments: string[] = [];
  let current: ChartPoint[] = [];

  const finishSegment = () => {
    if (current.length > 0) {
      segments.push(
        current
          .map(
            (point, index) =>
              `${index === 0 ? 'M' : 'L'} ${point.x} ${point.y}`,
          )
          .join(' '),
      );
      current = [];
    }
  };

  for (const point of points) {
    if (point === null) finishSegment();
    else current.push(point);
  }
  finishSegment();

  return segments;
}
