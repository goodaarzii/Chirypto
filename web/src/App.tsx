import { useCallback, useEffect, useRef, useState } from 'react';
import { AccountPanel } from './AccountPanel';
import {
  APIRequestError,
  fetchMarketAssetDetail,
  fetchMarketSnapshot,
  type MarketSnapshot,
} from './api';
import {
  useRealtimeQuotes,
  type LiveConnectionState,
  type LiveQuoteUpdate,
} from './realtime';
import {
  buildChartPoints,
  buildChartSegments,
  compareDecimalStrings,
  formatDecimalString,
  filterAssets,
  filterAssetsByMovement,
  paginateAssets,
  sortAssets,
  summarizeDailyMovement,
  type AssetMovementFilter,
  type AssetSortField,
  type ChartPoint,
  type MarketAsset,
  type SortDirection,
} from './market';

type Theme = 'dark' | 'light';

const themeStorageKey = 'chirypto-theme';
const assetPageSize = 5;
const movementFilterOptions: readonly {
  readonly value: AssetMovementFilter;
  readonly label: string;
}[] = [
  { value: 'all', label: 'All' },
  { value: 'gainers', label: 'Gainers' },
  { value: 'losers', label: 'Losers' },
  { value: 'unchanged', label: 'Unchanged' },
  { value: 'unavailable', label: 'Unavailable' },
];

function useBrowserOnlineStatus(): boolean {
  const [isOnline, setIsOnline] = useState(() => window.navigator.onLine);

  useEffect(() => {
    const handleOnline = () => setIsOnline(true);
    const handleOffline = () => setIsOnline(false);

    window.addEventListener('online', handleOnline);
    window.addEventListener('offline', handleOffline);
    return () => {
      window.removeEventListener('online', handleOnline);
      window.removeEventListener('offline', handleOffline);
    };
  }, []);

  return isOnline;
}

function readInitialTheme(): Theme {
  let savedTheme: string | null;
  try {
    savedTheme = window.localStorage.getItem(themeStorageKey);
  } catch {
    savedTheme = null;
  }

  if (savedTheme === 'dark' || savedTheme === 'light') return savedTheme;
  return window.matchMedia('(prefers-color-scheme: light)').matches
    ? 'light'
    : 'dark';
}

function useSelectedAssetId(): string | null {
  const [assetId, setAssetId] = useState(() => {
    const match = window.location.hash.match(/^#asset\/([a-z0-9-]+)$/);
    return match?.[1] ?? null;
  });

  useEffect(() => {
    const updateRoute = () => {
      const match = window.location.hash.match(/^#asset\/([a-z0-9-]+)$/);
      setAssetId(match?.[1] ?? null);
    };

    window.addEventListener('hashchange', updateRoute);
    if (!window.location.hash) window.location.hash = '#overview';
    return () => window.removeEventListener('hashchange', updateRoute);
  }, []);

  return assetId;
}

function useIsAccountPage(): boolean {
  const [isAccountPage, setIsAccountPage] = useState(
    () => window.location.hash === '#account',
  );

  useEffect(() => {
    const updateRoute = () =>
      setIsAccountPage(window.location.hash === '#account');

    window.addEventListener('hashchange', updateRoute);
    return () => window.removeEventListener('hashchange', updateRoute);
  }, []);

  return isAccountPage;
}

function formatPrice(price: string | null): string {
  if (price === null) return 'Unavailable';
  const rounded = formatDecimalString(price, 2);
  if (rounded === null) return 'Unavailable';
  const [whole, fraction] = rounded.replace(/^-/, '').split('.');
  const groupedWhole = new Intl.NumberFormat('en-US').format(BigInt(whole));
  return `${rounded.startsWith('-') ? '−' : ''}$${groupedWhole}.${fraction}`;
}

function formatChange(change: string | null): string {
  if (change === null) return 'Unavailable';
  const comparison = compareDecimalStrings(change, '0');
  const rounded = formatDecimalString(change, 2);
  if (comparison === null || rounded === null) return 'Unavailable';
  if (comparison > 0) return `+${rounded}%`;
  if (comparison < 0) return `−${rounded.replace(/^-/, '')}%`;
  return `${rounded.replace(/^-/, '')}%`;
}

function changeClass(change: string | null): string {
  if (change === null) return 'movement-unavailable';
  const value = compareDecimalStrings(change, '0');
  if (value === null) return 'movement-unavailable';
  if (value > 0) return 'movement-positive';
  if (value < 0) return 'movement-negative';
  return 'movement-flat';
}

function movementStrengthClass(change: string | null): string {
  if (change === null) return 'movement-soft';
  const magnitude = change.replace(/^[+-]/, '');
  const fiveComparison = compareDecimalStrings(magnitude, '5');
  if (fiveComparison === null) return 'movement-soft';
  if (fiveComparison >= 0) return 'movement-strong';
  const oneComparison = compareDecimalStrings(magnitude, '1');
  if (oneComparison !== null && oneComparison >= 0) return 'movement-medium';
  return 'movement-soft';
}

function marketSourceLabel(asset: MarketAsset): string {
  const freshness =
    asset.liveStale === true
      ? 'stale live update'
      : asset.liveStale === false
        ? 'non-stale; tier unavailable'
        : (asset.freshness ?? 'freshness unavailable');
  return `${asset.providerId ?? 'No quote source'} · ${freshness}`;
}

function formatTimestamp(value: string | null | undefined): string {
  if (!value) return 'Unavailable';
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return 'Unavailable';
  return (
    new Intl.DateTimeFormat('en-US', {
      dateStyle: 'medium',
      timeStyle: 'short',
      timeZone: 'UTC',
    }).format(date) + ' UTC'
  );
}

function marketErrorMessage(error: unknown): string {
  if (error instanceof APIRequestError && error.status === 503) {
    return 'The local synthetic market API is unavailable. Check the backend and retry.';
  }
  if (error instanceof APIRequestError && error.status === 404) {
    return 'No market data was found for this asset.';
  }
  return 'Market data could not be loaded. Check the API connection and retry.';
}

function AppHeader({
  theme,
  onThemeChange,
  isAccountPage,
}: {
  readonly theme: Theme;
  readonly onThemeChange: () => void;
  readonly isAccountPage: boolean;
}) {
  return (
    <header className="topbar">
      <a
        aria-label="Chirypto market overview"
        className="brand"
        href="#overview"
      >
        <span aria-hidden="true" className="brand-mark">
          <span />
          <span />
          <span />
        </span>
        <span className="brand-name">chirypto</span>
      </a>
      <div className="topbar-actions">
        <a className="topbar-section" href="#overview">
          Markets
        </a>
        <a
          aria-current={isAccountPage ? 'page' : undefined}
          className="account-nav-link"
          href="#account"
        >
          Account
        </a>
        <button
          aria-label={`Switch to ${theme === 'dark' ? 'light' : 'dark'} theme`}
          className="theme-toggle"
          onClick={onThemeChange}
          type="button"
        >
          <span aria-hidden="true">{theme === 'dark' ? '☼' : '◐'}</span>
          <span>{theme === 'dark' ? 'Light mode' : 'Dark mode'}</span>
        </button>
      </div>
    </header>
  );
}

function Heatmap({ assets }: { readonly assets: readonly MarketAsset[] }) {
  return (
    <section aria-labelledby="heatmap-title" className="panel heatmap-panel">
      <div className="panel-heading">
        <div>
          <p className="eyebrow">MARKET MAP</p>
          <h2 id="heatmap-title">Daily movers</h2>
        </div>
        <span className="panel-meta">Equal-size tiles · 1D close-to-close</span>
      </div>
      {assets.length === 0 ? (
        <p className="empty-state">No assets match your search.</p>
      ) : (
        <div className="heatmap-grid">
          {assets.map((asset) => (
            <a
              aria-label={`${asset.name} (${asset.symbol}), ${formatChange(asset.changePercent)} daily change, ${formatPrice(asset.priceUsd)}, ${marketSourceLabel(asset)}`}
              className={`heat-tile ${changeClass(asset.changePercent)} ${movementStrengthClass(asset.changePercent)}`}
              href={`#asset/${asset.id}`}
              key={asset.sourceKey ?? asset.id}
            >
              <span className="tile-symbol">{asset.symbol}</span>
              <span className="tile-name">{asset.name}</span>
              <span className="tile-change">
                {formatChange(asset.changePercent)}
              </span>
              <span className="tile-price">{formatPrice(asset.priceUsd)}</span>
              <span className="tile-source">{marketSourceLabel(asset)}</span>
            </a>
          ))}
        </div>
      )}
      <div aria-label="Movement legend" className="heatmap-legend">
        <span>
          <i className="legend-dot legend-up" /> Up
        </span>
        <span>
          <i className="legend-dot legend-down" /> Down
        </span>
        <span>Unavailable means no complete 1D close pair.</span>
        <span className="legend-explainer">
          Color and signed percentage show direction.
        </span>
      </div>
    </section>
  );
}

function AssetList({
  assets,
  query,
  onQueryChange,
}: {
  readonly assets: readonly MarketAsset[];
  readonly query: string;
  readonly onQueryChange: (query: string) => void;
}) {
  const [sort, setSort] = useState<{
    readonly field: AssetSortField;
    readonly direction: SortDirection;
  }>({ field: 'name', direction: 'ascending' });
  const [movementFilter, setMovementFilter] =
    useState<AssetMovementFilter>('all');
  const [pageNumber, setPageNumber] = useState(1);
  const visibleAssets = filterAssetsByMovement(assets, movementFilter);
  const sortedAssets = sortAssets(visibleAssets, sort.field, sort.direction);
  const pagination = paginateAssets(sortedAssets, pageNumber, assetPageSize);

  const updateSort = (field: AssetSortField) => {
    setPageNumber(1);
    setSort((current) => ({
      field,
      direction:
        current.field === field && current.direction === 'ascending'
          ? 'descending'
          : 'ascending',
    }));
  };

  const renderSortHeader = (
    field: AssetSortField,
    label: string,
    accessibleLabel = label,
  ) => {
    const active = sort.field === field;
    const nextDirection =
      active && sort.direction === 'ascending' ? 'descending' : 'ascending';

    return (
      <th
        aria-sort={active ? sort.direction : undefined}
        className={field === 'name' ? undefined : 'numeric'}
        scope="col"
      >
        <button
          aria-label={`Sort by ${accessibleLabel.toLocaleLowerCase()} ${nextDirection}`}
          className="sort-button"
          onClick={() => updateSort(field)}
          type="button"
        >
          {label}
          <span aria-hidden="true">
            {active ? (sort.direction === 'ascending' ? '↑' : '↓') : '↕'}
          </span>
        </button>
      </th>
    );
  };

  return (
    <section
      aria-labelledby="asset-list-title"
      className="panel asset-list-panel"
    >
      <div className="panel-heading list-heading">
        <div>
          <p className="eyebrow">ASSET DIRECTORY</p>
          <h2 id="asset-list-title">All assets</h2>
        </div>
        <span
          aria-label={`${visibleAssets.length} matching assets`}
          className="count-badge"
        >
          {visibleAssets.length}
        </span>
      </div>
      <label className="search-box">
        <span aria-hidden="true" className="search-icon">
          ⌕
        </span>
        <span className="visually-hidden">Search by name or symbol</span>
        <input
          aria-label="Search assets by name or symbol"
          onChange={(event) => {
            setPageNumber(1);
            onQueryChange(event.target.value);
          }}
          placeholder="Search assets…"
          type="search"
          value={query}
        />
      </label>
      <div
        aria-label="Filter by daily movement"
        className="movement-filters"
        role="group"
      >
        {movementFilterOptions.map((option) => (
          <button
            aria-pressed={movementFilter === option.value}
            className="movement-filter-button"
            key={option.value}
            onClick={() => {
              setPageNumber(1);
              setMovementFilter(option.value);
            }}
            type="button"
          >
            {option.label}
          </button>
        ))}
      </div>
      <p aria-atomic="true" className="pagination-status" role="status">
        {visibleAssets.length === 0
          ? 'No matching assets.'
          : `Showing ${pagination.startIndex + 1}–${pagination.endIndex} of ${sortedAssets.length} assets`}
      </p>
      {visibleAssets.length === 0 ? (
        <p className="empty-state list-empty">
          {assets.length === 0
            ? `No assets match “${query}”. Try a name or symbol.`
            : movementFilter === 'unavailable'
              ? 'No assets with unavailable 1D data match this search.'
              : `No ${movementFilter} match this search.`}
        </p>
      ) : (
        <div className="table-scroll">
          <table>
            <thead>
              <tr>
                {renderSortHeader('name', 'Asset')}
                {renderSortHeader('priceUsd', 'Price')}
                {renderSortHeader('changePercent', '1D', 'daily change')}
              </tr>
            </thead>
            <tbody>
              {pagination.items.map((asset) => (
                <tr key={asset.sourceKey ?? asset.id}>
                  <td>
                    <a className="asset-cell" href={`#asset/${asset.id}`}>
                      <span className="asset-monogram" aria-hidden="true">
                        {asset.symbol.slice(0, 1)}
                      </span>
                      <span>
                        <strong>{asset.name}</strong>
                        <small>{asset.symbol}</small>
                        <small className="asset-source">
                          {marketSourceLabel(asset)}
                        </small>
                      </span>
                    </a>
                  </td>
                  <td className="numeric price-cell">
                    {formatPrice(asset.priceUsd)}
                  </td>
                  <td className={`numeric ${changeClass(asset.changePercent)}`}>
                    {formatChange(asset.changePercent)}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      {sortedAssets.length > 0 && (
        <nav aria-label="Asset table pages" className="asset-pagination">
          <div className="pagination-controls">
            <span>
              Page {pagination.currentPage} of {pagination.pageCount}
            </span>
            <button
              aria-label="Previous asset page"
              className="pagination-button"
              disabled={pagination.currentPage === 1}
              onClick={() => setPageNumber(pagination.currentPage - 1)}
              type="button"
            >
              Previous
            </button>
            <button
              aria-label="Next asset page"
              className="pagination-button"
              disabled={pagination.currentPage === pagination.pageCount}
              onClick={() => setPageNumber(pagination.currentPage + 1)}
              type="button"
            >
              Next
            </button>
          </div>
        </nav>
      )}
      <p className="table-footnote">
        Daily movement uses complete UTC daily closes; provider and freshness
        details appear on each asset page.
      </p>
    </section>
  );
}

function Overview({
  snapshot,
  error,
  onRetry,
  liveConnection,
}: {
  readonly snapshot: MarketSnapshot | null;
  readonly error: string | null;
  readonly onRetry: () => void;
  readonly liveConnection: LiveConnectionState;
}) {
  const [query, setQuery] = useState('');
  const assets = snapshot?.assets ?? [];
  const summary = summarizeDailyMovement(assets);
  const filteredAssets = filterAssets(assets, query);
  const isStale =
    assets.some((asset) => asset.isStaleCache) ||
    Boolean(snapshot?.overview.is_stale_cache);
  const hasStaleQuotes =
    assets.some(
      (asset) => asset.freshness === 'stale' || asset.liveStale === true,
    ) || (snapshot?.overview.stale_quote_count ?? 0) > 0;

  return (
    <main className="page-shell" id="main-content" tabIndex={-1}>
      <section aria-labelledby="overview-title" className="page-intro">
        <div>
          <p className="eyebrow">
            PUBLIC MARKET VIEW <span className="eyebrow-dot" />
          </p>
          <h1 id="overview-title">Market overview</h1>
          <p className="intro-copy">
            A calm, quick read on the market — without the noise.
          </p>
        </div>
        <div
          aria-label="Synthetic backend data, not live market data"
          className="demo-status"
        >
          <span aria-hidden="true" className="status-dot" />
          <span>
            <strong>SYNTHETIC API DATA</strong>
            <small>Not live</small>
          </span>
        </div>
      </section>

      <section aria-label="Daily market summary" className="summary-strip">
        <div className="summary-item">
          <span className="summary-label">Canonical assets</span>
          <strong>
            {(snapshot?.overview.canonical_asset_count ?? 0)
              .toString()
              .padStart(2, '0')}
          </strong>
          <span className="summary-caption">backend catalog</span>
        </div>
        <div className="summary-item">
          <span className="summary-label">Moving up</span>
          <strong className="movement-positive">
            {summary.gainers.toString().padStart(2, '0')}
          </strong>
          <span className="summary-caption">positive daily close</span>
        </div>
        <div className="summary-item">
          <span className="summary-label">Moving down</span>
          <strong className="movement-negative">
            {summary.losers.toString().padStart(2, '0')}
          </strong>
          <span className="summary-caption">negative daily close</span>
        </div>
        <div className="summary-item summary-source">
          <span className="summary-label">Data source</span>
          <strong>Local synthetic backend</strong>
          <span className="summary-caption">
            {isStale
              ? `Stale cache${hasStaleQuotes ? ' · stale quotes' : ''}`
              : hasStaleQuotes
                ? 'Stale quotes'
                : liveConnection.status === 'connected'
                  ? 'Synthetic stream connected'
                  : 'Synthetic snapshot'}
            {snapshot
              ? ` · Retrieved ${formatTimestamp(snapshot.retrievedAt)}`
              : ''}
          </span>
          {snapshot ? (
            <span className="summary-caption">
              Fresh {snapshot.overview.fresh_quote_count} · delayed{' '}
              {snapshot.overview.delayed_quote_count} · stale{' '}
              {snapshot.overview.stale_quote_count} · unquoted{' '}
              {snapshot.overview.unquoted_asset_count}
            </span>
          ) : null}
        </div>
      </section>

      <div
        aria-live="polite"
        className={`live-connection live-${liveConnection.status}`}
        role="status"
      >
        <span aria-hidden="true" className="live-indicator" />
        <span>
          <strong>Live quote stream: {liveConnection.status}</strong>
          <small>{liveConnection.message}</small>
        </span>
        {liveConnection.subscribedAssets > 0 ? (
          <span>{liveConnection.subscribedAssets} assets subscribed</span>
        ) : null}
      </div>

      {error ? (
        <section aria-live="polite" className="market-error" role="alert">
          <p>{error}</p>
          <button className="pagination-button" onClick={onRetry} type="button">
            Retry market data
          </button>
        </section>
      ) : snapshot === null ? (
        <p className="market-loading" role="status">
          Loading synthetic market data…
        </p>
      ) : null}

      <div className="market-layout">
        <div className="market-main-column">
          <Heatmap assets={filteredAssets} />
          <aside className="market-note">
            <span aria-hidden="true" className="note-mark">
              i
            </span>
            <p>
              These locally seeded backend values are synthetic, not current
              market prices, investment advice, or an execution quote.
            </p>
          </aside>
        </div>
        <AssetList
          assets={filteredAssets}
          onQueryChange={setQuery}
          query={query}
        />
      </div>

      <footer className="page-footer">
        <span>
          CHIRYPTO <span aria-hidden="true">/</span> MARKET INTELLIGENCE
        </span>
        <span>Local backend · Synthetic values only</span>
      </footer>
    </main>
  );
}

function Chart({ asset }: { readonly asset: MarketAsset }) {
  const chartWidth = 740;
  const chartHeight = 170;
  const points = buildChartPoints(
    asset.dailyHistory.map((sample) => sample.close),
    chartWidth,
    chartHeight,
  );
  const segments = buildChartSegments(points);
  const validSamples = points.filter(
    (point): point is ChartPoint => point !== null,
  );
  const missingSamples = points.length - validSamples.length;

  return (
    <section aria-labelledby="history-title" className="panel chart-panel">
      <div className="panel-heading chart-heading">
        <div>
          <p className="eyebrow">PRICE HISTORY</p>
          <h2 id="history-title">Daily close history</h2>
        </div>
        <span className="chart-unit">
          USD <span aria-hidden="true">·</span> {validSamples.length} closes
        </span>
      </div>
      <svg
        aria-label={`Synthetic backend daily close chart for ${asset.name}`}
        className="price-chart"
        role="img"
        viewBox="0 0 780 236"
      >
        <title>{asset.name} synthetic backend daily closes</title>
        <desc>
          {validSamples.length} daily closes in US dollars.{' '}
          {missingSamples > 0
            ? `${missingSamples} missing sample shown as a gap.`
            : 'No samples are missing.'}
        </desc>
        <g className="chart-grid" aria-hidden="true">
          <line x1="20" x2="760" y1="30" y2="30" />
          <line x1="20" x2="760" y1="88" y2="88" />
          <line x1="20" x2="760" y1="146" y2="146" />
          <line x1="20" x2="760" y1="204" y2="204" />
        </g>
        <g transform="translate(20 20)">
          {segments.map((segment, index) => (
            <path className="chart-line" d={segment} key={`segment-${index}`} />
          ))}
          {validSamples.map((point) => (
            <circle
              className="chart-point"
              cx={point.x}
              cy={point.y}
              key={point.index}
              r="4"
            />
          ))}
        </g>
        <text className="chart-axis-label" x="20" y="229">
          {asset.dailyHistory[0]?.label ?? 'No history'}
        </text>
        <text className="chart-axis-label" textAnchor="end" x="760" y="229">
          {asset.dailyHistory.at(-1)?.label ?? 'No history'}
        </text>
      </svg>
      <div className="chart-caption">
        <span>
          <i className="chart-legend-line" /> Synthetic close
        </span>
        <span>Missing observations remain gaps — never zero.</span>
      </div>
      <details className="chart-data">
        <summary>View daily values</summary>
        <div className="chart-data-scroll">
          <table
            aria-label={`${asset.name} daily close values`}
            className="chart-data-table"
          >
            <thead>
              <tr>
                <th scope="col">UTC date</th>
                <th scope="col">Close (USD)</th>
              </tr>
            </thead>
            <tbody>
              {asset.dailyHistory.map((sample) => (
                <tr key={sample.label}>
                  <th scope="row">{sample.label}</th>
                  <td>
                    {sample.close === null
                      ? 'Unavailable'
                      : formatPrice(sample.close)}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      </details>
    </section>
  );
}

function AssetDetail({
  asset,
  loading,
  error,
  onRetry,
}: {
  readonly asset: MarketAsset;
  readonly loading: boolean;
  readonly error: string | null;
  readonly onRetry: () => void;
}) {
  return (
    <main className="page-shell detail-page" id="main-content" tabIndex={-1}>
      <a className="back-link" href="#overview">
        <span aria-hidden="true">←</span> Back to overview
      </a>
      <section className="detail-hero">
        <div className="detail-identity">
          <span aria-hidden="true" className="detail-monogram">
            {asset.symbol.slice(0, 1)}
          </span>
          <div>
            <p className="eyebrow">
              ASSET DETAIL <span className="eyebrow-dot" />
            </p>
            <h1>
              {asset.name} <span>{asset.symbol}</span>
            </h1>
          </div>
        </div>
        <div className="detail-price">
          <strong>{formatPrice(asset.priceUsd)}</strong>
          <span className={changeClass(asset.changePercent)}>
            {formatChange(asset.changePercent)} <small>1D</small>
          </span>
        </div>
      </section>

      <div className="detail-layout">
        {loading ? (
          <section
            aria-live="polite"
            className="panel chart-panel"
            role="status"
          >
            Loading quote and daily candles…
          </section>
        ) : error ? (
          <section
            aria-live="polite"
            className="panel chart-panel"
            role="alert"
          >
            <p>{error}</p>
            <button
              className="pagination-button"
              onClick={onRetry}
              type="button"
            >
              Retry asset data
            </button>
          </section>
        ) : (
          <Chart asset={asset} />
        )}
        <aside className="detail-aside">
          <section
            aria-labelledby="data-status-title"
            className="panel data-status-panel"
          >
            <p className="eyebrow">DATA STATUS</p>
            <h2 id="data-status-title">Market data source</h2>
            <dl className="data-facts">
              <div>
                <dt>Source</dt>
                <dd>{asset.providerId ?? 'No provider quote'}</dd>
              </div>
              <div>
                <dt>Freshness</dt>
                <dd>
                  <span className="status-pill">
                    {asset.liveStale === true
                      ? 'stale live update'
                      : asset.liveStale === false
                        ? 'live update · tier unknown'
                        : (asset.freshness ?? 'unavailable')}{' '}
                    · synthetic
                  </span>
                </dd>
              </div>
              <div>
                <dt>Quote</dt>
                <dd>USD</dd>
              </div>
              <div>
                <dt>Event time</dt>
                <dd>{formatTimestamp(asset.eventTime)}</dd>
              </div>
              <div>
                <dt>Received</dt>
                <dd>{formatTimestamp(asset.receivedAt)}</dd>
              </div>
              <div>
                <dt>Processed</dt>
                <dd>{formatTimestamp(asset.processedAt)}</dd>
              </div>
              <div>
                <dt>History source</dt>
                <dd>{asset.providerAssetId ?? 'Unavailable'}</dd>
              </div>
            </dl>
          </section>
          <section className="detail-callout">
            <span aria-hidden="true">✳</span>
            <div>
              <strong>Local synthetic data only</strong>
              <p>
                This backend fixture is for development. It is not live market
                data or a guaranteed execution quote.
              </p>
            </div>
          </section>
        </aside>
      </div>
      <footer className="page-footer">
        <span>
          CHIRYPTO <span aria-hidden="true">/</span> MARKET INTELLIGENCE
        </span>
        <span>Local backend · Synthetic values only</span>
      </footer>
    </main>
  );
}

function NotFound() {
  return (
    <main className="page-shell not-found" id="main-content" tabIndex={-1}>
      <p className="eyebrow">ASSET NOT FOUND</p>
      <h1>Asset not found.</h1>
      <p>This canonical asset is not present in the backend catalog.</p>
      <a className="back-link" href="#overview">
        ← Return to market overview
      </a>
    </main>
  );
}

export default function App() {
  const [theme, setTheme] = useState<Theme>(readInitialTheme);
  const isOnline = useBrowserOnlineStatus();
  const isAccountPage = useIsAccountPage();
  const selectedAssetId = useSelectedAssetId();
  const previousAssetId = useRef(selectedAssetId);
  const previousAccountPage = useRef(isAccountPage);
  const [snapshot, setSnapshot] = useState<MarketSnapshot | null>(null);
  const [marketErrorState, setMarketErrorState] = useState<{
    readonly reload: number;
    readonly message: string;
  } | null>(null);
  const [marketReload, setMarketReload] = useState(0);
  const [detail, setDetail] = useState<{
    readonly assetId: string;
    readonly sourceKey: string | undefined;
    readonly reload: number;
    readonly asset: MarketAsset;
  } | null>(null);
  const [detailErrorState, setDetailErrorState] = useState<{
    readonly assetId: string;
    readonly sourceKey: string | undefined;
    readonly reload: number;
    readonly message: string;
  } | null>(null);
  const [detailReload, setDetailReload] = useState(0);
  const assets = snapshot?.assets ?? [];
  const selectedAsset = assets.find((asset) => asset.id === selectedAssetId);
  const selectedAssetName = selectedAsset?.name;
  const selectedAssetSymbol = selectedAsset?.symbol;
  const selectedAssetProviderId = selectedAsset?.providerId;
  const selectedAssetProviderAssetId = selectedAsset?.providerAssetId;
  const selectedAssetSourceKey = selectedAsset?.sourceKey;
  const loadedDetail =
    detail !== null &&
    detail.assetId === selectedAsset?.id &&
    detail.sourceKey === selectedAsset?.sourceKey &&
    detail.reload === detailReload
      ? detail.asset
      : null;
  const detailAsset =
    loadedDetail && selectedAsset
      ? {
          ...loadedDetail,
          priceUsd: selectedAsset.priceUsd,
          providerId: selectedAsset.providerId,
          eventTime: selectedAsset.eventTime,
          receivedAt: selectedAsset.receivedAt,
          processedAt: selectedAsset.processedAt,
          freshness: selectedAsset.freshness,
          liveStale: selectedAsset.liveStale,
          isStaleCache: selectedAsset.isStaleCache,
        }
      : (loadedDetail ?? selectedAsset);
  const marketError =
    marketErrorState?.reload === marketReload ? marketErrorState.message : null;
  const detailError =
    detailErrorState !== null &&
    detailErrorState.assetId === selectedAsset?.id &&
    detailErrorState.sourceKey === selectedAsset?.sourceKey &&
    detailErrorState.reload === detailReload
      ? detailErrorState.message
      : null;
  const detailLoading =
    selectedAsset !== undefined &&
    loadedDetail === null &&
    detailError === null;
  const applyPreferenceTheme = useCallback(
    (preference: 'system' | 'light' | 'dark') => {
      if (preference === 'system') {
        setTheme(
          window.matchMedia('(prefers-color-scheme: light)').matches
            ? 'light'
            : 'dark',
        );
      } else {
        setTheme(preference);
      }
    },
    [],
  );

  const refreshSnapshot = useCallback(
    async (signal?: AbortSignal): Promise<MarketSnapshot> => {
      try {
        const next = await fetchMarketSnapshot(signal);
        setSnapshot(next);
        setMarketErrorState(null);
        return next;
      } catch (error) {
        if (!signal?.aborted) {
          setMarketErrorState({
            reload: marketReload,
            message: marketErrorMessage(error),
          });
        }
        throw error;
      }
    },
    [marketReload],
  );

  const recoverSnapshot = useCallback(async () => {
    await refreshSnapshot();
    setDetailReload((count) => count + 1);
  }, [refreshSnapshot]);

  const applyLiveQuote = useCallback((quote: LiveQuoteUpdate) => {
    setSnapshot((current) => {
      if (!current) return current;
      return {
        ...current,
        assets: current.assets.map((asset) => {
          if (
            asset.id !== quote.assetId ||
            (asset.providerId !== null &&
              asset.providerId !== undefined &&
              asset.providerId !== quote.providerId) ||
            (asset.eventTime &&
              Date.parse(asset.eventTime) >= Date.parse(quote.eventTime))
          ) {
            return asset;
          }
          return {
            ...asset,
            priceUsd: quote.price,
            providerId: quote.providerId,
            eventTime: quote.eventTime,
            receivedAt: quote.receivedAt,
            processedAt: quote.processedAt,
            freshness: quote.isStale ? 'stale' : null,
            liveStale: quote.isStale,
          };
        }),
      };
    });
  }, []);
  const liveConnection = useRealtimeQuotes({
    assetIDs: assets.map((asset) => asset.id),
    enabled: snapshot !== null,
    onQuote: applyLiveQuote,
    recoverSnapshot,
  });

  useEffect(() => {
    const controller = new AbortController();
    const timer = window.setTimeout(() => {
      void refreshSnapshot(controller.signal).catch(() => undefined);
    }, 0);
    return () => {
      window.clearTimeout(timer);
      controller.abort();
    };
  }, [marketReload, refreshSnapshot]);

  useEffect(() => {
    if (!selectedAssetId || !selectedAssetName || !selectedAssetSymbol) return;
    const asset: MarketAsset = {
      id: selectedAssetId,
      name: selectedAssetName,
      symbol: selectedAssetSymbol,
      priceUsd: null,
      changePercent: null,
      dailyHistory: [],
      providerId: selectedAssetProviderId,
      providerAssetId: selectedAssetProviderAssetId,
      sourceKey: selectedAssetSourceKey,
    };
    const controller = new AbortController();
    fetchMarketAssetDetail(asset, controller.signal)
      .then(({ asset }) => {
        setDetail({
          assetId: asset.id,
          sourceKey: selectedAssetSourceKey,
          reload: detailReload,
          asset,
        });
      })
      .catch((error: unknown) => {
        if (controller.signal.aborted) return;
        setDetailErrorState({
          assetId: asset.id,
          sourceKey: selectedAssetSourceKey,
          reload: detailReload,
          message: marketErrorMessage(error),
        });
      });
    return () => controller.abort();
  }, [
    selectedAssetId,
    selectedAssetName,
    selectedAssetSymbol,
    selectedAssetProviderId,
    selectedAssetProviderAssetId,
    selectedAssetSourceKey,
    detailReload,
  ]);

  useEffect(() => {
    if (
      previousAssetId.current === selectedAssetId &&
      previousAccountPage.current === isAccountPage
    ) {
      return;
    }
    previousAssetId.current = selectedAssetId;
    previousAccountPage.current = isAccountPage;
    document.getElementById('main-content')?.focus();
  }, [isAccountPage, selectedAssetId]);

  useEffect(() => {
    document.documentElement.dataset.theme = theme;
    try {
      window.localStorage.setItem(themeStorageKey, theme);
    } catch {
      // Theme selection still works for this page when browser storage is unavailable.
    }
  }, [theme]);

  return (
    <div className="app-shell">
      <a className="skip-link" href="#main-content">
        Skip to main content
      </a>
      <AppHeader
        isAccountPage={isAccountPage}
        onThemeChange={() =>
          setTheme((current) => (current === 'dark' ? 'light' : 'dark'))
        }
        theme={theme}
      />
      {!isOnline && (
        <div className="network-status" role="status">
          Your browser reports that you are offline. Market and account requests
          may fail.
        </div>
      )}
      {isAccountPage ? (
        <main
          className="page-shell account-page"
          id="main-content"
          tabIndex={-1}
        >
          <section aria-labelledby="account-page-title" className="page-intro">
            <div>
              <p className="eyebrow">PERSONAL SPACE</p>
              <h1 id="account-page-title">Account</h1>
              <p className="intro-copy">
                Manage your watchlists, preferences, and alert rules.
              </p>
            </div>
            <a className="back-link" href="#overview">
              ← Back to markets
            </a>
          </section>
          <AccountPanel assets={assets} onThemeChange={applyPreferenceTheme} />
        </main>
      ) : selectedAssetId ? (
        snapshot === null ? (
          <main
            className="page-shell not-found"
            id="main-content"
            tabIndex={-1}
          >
            {marketError ? (
              <section aria-live="polite" className="market-error" role="alert">
                <p>{marketError}</p>
                <button
                  className="pagination-button"
                  onClick={() => setMarketReload((count) => count + 1)}
                  type="button"
                >
                  Retry market data
                </button>
              </section>
            ) : (
              <p role="status">Loading market data…</p>
            )}
            <a className="back-link" href="#overview">
              ← Return to market overview
            </a>
          </main>
        ) : detailAsset ? (
          <AssetDetail
            asset={detailAsset}
            error={detailError}
            loading={detailLoading}
            onRetry={() => setDetailReload((count) => count + 1)}
          />
        ) : (
          <NotFound />
        )
      ) : (
        <Overview
          error={marketError}
          liveConnection={liveConnection}
          onRetry={() => setMarketReload((count) => count + 1)}
          snapshot={snapshot}
        />
      )}
    </div>
  );
}
