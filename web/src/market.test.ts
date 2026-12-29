import { describe, expect, it } from 'vitest';
import {
  buildChartPoints,
  buildChartSegments,
  compareDecimalStrings,
  formatDecimalString,
  filterAssets,
  filterAssetsByMovement,
  marketAssets,
  paginateAssets,
  sortAssets,
  summarizeDailyMovement,
} from './market';

describe('market demo data helpers', () => {
  it('searches asset names and symbols without case sensitivity', () => {
    expect(
      filterAssets(marketAssets, '  eth  ').map((asset) => asset.symbol),
    ).toEqual(['ETH']);
    expect(
      filterAssets(marketAssets, 'card').map((asset) => asset.symbol),
    ).toEqual(['ADA']);
    expect(filterAssets(marketAssets, '   ')).toHaveLength(marketAssets.length);
  });

  it('filters assets by daily movement without mutating the input', () => {
    const assets = [
      { ...marketAssets[0], changePercent: '1.25' },
      { ...marketAssets[1], changePercent: '-0.50' },
      { ...marketAssets[2], changePercent: '0' },
      { ...marketAssets[3], changePercent: 'unknown' },
    ];

    expect(
      filterAssetsByMovement(assets, 'gainers').map((asset) => asset.symbol),
    ).toEqual(['BTC']);
    expect(
      filterAssetsByMovement(assets, 'losers').map((asset) => asset.symbol),
    ).toEqual(['ETH']);
    expect(
      filterAssetsByMovement(assets, 'unchanged').map((asset) => asset.symbol),
    ).toEqual(['SOL']);
    expect(
      filterAssetsByMovement(assets, 'unavailable').map(
        (asset) => asset.symbol,
      ),
    ).toEqual([assets[3].symbol]);
    expect(filterAssetsByMovement(assets, 'all')).toEqual(assets);
    expect(assets.map((asset) => asset.changePercent)).toEqual([
      '1.25',
      '-0.50',
      '0',
      'unknown',
    ]);
  });

  it('sorts assets by name and numeric market values without mutating input', () => {
    const assets = [
      { ...marketAssets[0], name: 'Zeta', priceUsd: '10', changePercent: '2' },
      { ...marketAssets[1], name: 'Alpha', priceUsd: '2', changePercent: '-1' },
      { ...marketAssets[2], name: 'Beta', priceUsd: '20', changePercent: '0' },
    ];

    expect(
      sortAssets(assets, 'name', 'ascending').map((asset) => asset.name),
    ).toEqual(['Alpha', 'Beta', 'Zeta']);
    expect(
      sortAssets(assets, 'priceUsd', 'ascending').map((asset) => asset.symbol),
    ).toEqual(['ETH', 'BTC', 'SOL']);
    expect(
      sortAssets(assets, 'changePercent', 'ascending').map(
        (asset) => asset.symbol,
      ),
    ).toEqual(['ETH', 'SOL', 'BTC']);
    expect(
      sortAssets(assets, 'changePercent', 'descending').map(
        (asset) => asset.symbol,
      ),
    ).toEqual(['BTC', 'SOL', 'ETH']);
    expect(assets.map((asset) => asset.name)).toEqual([
      'Zeta',
      'Alpha',
      'Beta',
    ]);
  });

  it('compares and formats high-precision market decimals without float rounding', () => {
    expect(
      compareDecimalStrings('9007199254740993.10', '9007199254740993.2'),
    ).toBe(-1);
    expect(
      filterAssetsByMovement(
        [{ ...marketAssets[0], changePercent: '0.0000000000000000001' }],
        'gainers',
      ),
    ).toHaveLength(1);
    expect(formatDecimalString('12345678901234567890.995', 2)).toBe(
      '12345678901234567891.00',
    );
    expect(formatDecimalString('-0.005', 2)).toBe('-0.01');
  });

  it('paginates assets and clamps pages to available results', () => {
    const assets = marketAssets.slice(0, 6);

    expect(paginateAssets(assets, 1, 5)).toEqual({
      items: assets.slice(0, 5),
      currentPage: 1,
      pageCount: 2,
      startIndex: 0,
      endIndex: 5,
    });
    expect(paginateAssets(assets, 2, 5)).toEqual({
      items: assets.slice(5, 10),
      currentPage: 2,
      pageCount: 2,
      startIndex: 5,
      endIndex: 6,
    });
    expect(paginateAssets(assets, 99, 5).currentPage).toBe(2);
    expect(paginateAssets([], 1, 5)).toEqual({
      items: [],
      currentPage: 1,
      pageCount: 1,
      startIndex: 0,
      endIndex: 0,
    });
  });

  it('counts positive, negative, and unchanged daily movements', () => {
    expect(
      summarizeDailyMovement([
        { ...marketAssets[0], changePercent: '0.00' },
        { ...marketAssets[1], changePercent: '1.25' },
        { ...marketAssets[2], changePercent: '-2.50' },
        { ...marketAssets[3], changePercent: null },
      ]),
    ).toEqual({
      assets: 4,
      gainers: 1,
      losers: 1,
      unchanged: 1,
      unavailable: 1,
    });
  });

  it('keeps daily moves aligned with the final two synthetic closes', () => {
    for (const asset of marketAssets) {
      const previous = asset.dailyHistory.at(-2)?.close;
      const latest = asset.dailyHistory.at(-1)?.close;
      if (
        previous === null ||
        previous === undefined ||
        latest === null ||
        latest === undefined
      ) {
        throw new Error(`${asset.symbol} needs two final close samples`);
      }

      const changePercent = (
        (Number(latest) / Number(previous) - 1) *
        100
      ).toFixed(2);
      expect(asset.changePercent).toBe(changePercent);
    }
  });

  it('leaves missing samples as gaps instead of drawing them as zero', () => {
    const points = buildChartPoints(['10', null, '12'], 100, 40);

    expect(points[1]).toBeNull();
    expect(buildChartSegments(points)).toHaveLength(2);
  });

  it('preserves tiny high-precision differences in chart coordinates', () => {
    const points = buildChartPoints(
      ['100000000000000000000.000001', '100000000000000000000.000002'],
      100,
      40,
    );
    expect(points[0]?.y).toBe(40);
    expect(points[1]?.y).toBe(0);
  });

  it('centers a single or constant series and ignores invalid samples', () => {
    expect(buildChartPoints(['5'], 100, 40)).toEqual([
      { index: 0, x: 50, y: 20 },
    ]);
    expect(buildChartPoints(['5', '5'], 100, 40)).toEqual([
      { index: 0, x: 0, y: 20 },
      { index: 1, x: 100, y: 20 },
    ]);
    expect(buildChartPoints(['bad', null], 100, 40)).toEqual([null, null]);
  });
});
