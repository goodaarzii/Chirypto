package coinlore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/goodaarzii/Chirypto/internal/market"
)

const (
	ProviderID         market.ProviderID = "coinlore.v2"
	providerBaseURL                      = "https://api.coinlore.net/api/v2/"
	requestTimeout                       = 10 * time.Second
	minRequestInterval                   = time.Second
	maxResponseBytes                     = 8 << 20
	maxAssetIDs                          = 100
	maxCandleDays                        = 365
)

type Adapter struct {
	client             *http.Client
	clock              func() time.Time
	minRequestInterval time.Duration
	rateMu             sync.Mutex
	nextRequest        time.Time
}

var _ market.Provider = (*Adapter)(nil)

func New() *Adapter {
	return &Adapter{
		client: &http.Client{
			Timeout: requestTimeout,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		clock:              time.Now,
		minRequestInterval: minRequestInterval,
	}
}

func (a *Adapter) Metadata() market.ProviderMetadata {
	return market.ProviderMetadata{
		ID:          ProviderID,
		Name:        "CoinLore",
		Attribution: "Data provided by CoinLore",
	}
}

func (a *Adapter) Capabilities() market.ProviderCapabilities {
	return market.ProviderCapabilities{Assets: true, Quotes: true, Candles: true}
}

func (a *Adapter) FetchAssets(ctx context.Context) ([]market.ProviderAsset, error) {
	var response struct {
		Data []struct {
			ID     string `json:"id"`
			Symbol string `json:"symbol"`
			Name   string `json:"name"`
		} `json:"data"`
	}
	if err := a.getJSON(ctx, "assets/", nil, &response); err != nil {
		return nil, fmt.Errorf("fetch CoinLore assets: %w", err)
	}
	if len(response.Data) == 0 {
		return nil, errors.New("CoinLore assets response is empty")
	}
	assets := make([]market.ProviderAsset, 0, len(response.Data))
	seen := make(map[string]struct{}, len(response.Data))
	for _, item := range response.Data {
		if !numericID(item.ID) {
			return nil, errors.New("CoinLore assets response contains an invalid provider ID")
		}
		asset := market.ProviderAsset{ProviderAssetID: item.ID, Symbol: item.Symbol, Name: item.Name}
		if err := asset.Validate(); err != nil {
			return nil, fmt.Errorf("CoinLore assets response contains an invalid asset: %w", err)
		}
		if _, exists := seen[item.ID]; exists {
			return nil, errors.New("CoinLore assets response contains a duplicate provider ID")
		}
		seen[item.ID] = struct{}{}
		assets = append(assets, asset)
	}
	return assets, nil
}

func (a *Adapter) FetchQuotes(ctx context.Context, providerAssetIDs []string, quoteCurrency string) ([]market.ProviderQuote, error) {
	ids, err := normalizeIDs(providerAssetIDs)
	if err != nil {
		return nil, err
	}
	if quoteCurrency != "USD" {
		return nil, errors.New("CoinLore adapter supports USD quotes only")
	}
	query := url.Values{}
	query.Set("ids", strings.Join(ids, ","))
	query.Set("vs", "usd")
	var response struct {
		Data map[string]struct {
			ID     string            `json:"id"`
			Prices map[string]string `json:"prices"`
		} `json:"data"`
		Meta struct {
			SyncedAt string `json:"synced_at"`
		} `json:"meta"`
	}
	if err := a.getJSON(ctx, "price/", query, &response); err != nil {
		return nil, fmt.Errorf("fetch CoinLore quotes: %w", err)
	}
	snapshotTime, err := market.ParseTimestamp(response.Meta.SyncedAt)
	if err != nil {
		return nil, errors.New("CoinLore quote response has an invalid snapshot timestamp")
	}
	requested := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		requested[id] = struct{}{}
	}
	quotesByID := make(map[string]market.ProviderQuote, len(response.Data))
	for _, item := range response.Data {
		if !numericID(item.ID) {
			return nil, errors.New("CoinLore quote response contains an invalid provider ID")
		}
		if _, ok := requested[item.ID]; !ok {
			return nil, errors.New("CoinLore quote response contains an unrequested provider ID")
		}
		if _, duplicate := quotesByID[item.ID]; duplicate {
			return nil, errors.New("CoinLore quote response contains a duplicate provider ID")
		}
		price := item.Prices["USD"]
		if _, err := market.ParseDecimal(price); err != nil {
			return nil, errors.New("CoinLore quote response contains an invalid USD price")
		}
		quotesByID[item.ID] = market.ProviderQuote{
			ProviderAssetID: item.ID,
			QuoteCurrency:   "USD",
			Price:           price,
			EventTime:       snapshotTime.Format(time.RFC3339Nano),
		}
	}
	if len(quotesByID) != len(ids) {
		return nil, errors.New("CoinLore quote response did not contain every requested asset")
	}
	quotes := make([]market.ProviderQuote, 0, len(ids))
	for _, id := range ids {
		quotes = append(quotes, quotesByID[id])
	}
	return quotes, nil
}

func (a *Adapter) FetchCandles(ctx context.Context, providerAssetIDs []string, quoteCurrency, interval string, startTime, endTime time.Time) ([]market.ProviderCandle, error) {
	ids, err := normalizeIDs(providerAssetIDs)
	if err != nil {
		return nil, err
	}
	if len(ids) != 1 {
		return nil, errors.New("CoinLore candle requests support one provider asset at a time")
	}
	if quoteCurrency != "USD" || interval != "1d" {
		return nil, errors.New("CoinLore candles support USD and the 1d interval only")
	}
	if startTime.IsZero() || endTime.IsZero() || !startTime.Before(endTime) {
		return nil, errors.New("CoinLore candle request time range is invalid")
	}
	oldestSupported := a.clock().UTC().Truncate(24*time.Hour).AddDate(0, 0, -(maxCandleDays - 1))
	if startTime.UTC().Before(oldestSupported) {
		return nil, errors.New("CoinLore candle history is limited to the most recent 365 days")
	}
	query := url.Values{}
	query.Set("coin", ids[0])
	query.Set("limit", strconv.Itoa(maxCandleDays))
	var response struct {
		Data []struct {
			Time   string `json:"time"`
			Open   string `json:"open"`
			High   string `json:"high"`
			Low    string `json:"low"`
			Close  string `json:"close"`
			Volume string `json:"volume"`
		} `json:"data"`
	}
	if err := a.getJSON(ctx, "coin/ohlcv/", query, &response); err != nil {
		return nil, fmt.Errorf("fetch CoinLore candles: %w", err)
	}
	startUTC := startTime.UTC()
	endUTC := endTime.UTC()
	candles := make([]market.ProviderCandle, 0, len(response.Data))
	seen := make(map[time.Time]struct{}, len(response.Data))
	for _, item := range response.Data {
		openTime, err := market.ParseTimestamp(item.Time)
		if err != nil || openTime.Hour() != 0 || openTime.Minute() != 0 || openTime.Second() != 0 || openTime.Nanosecond() != 0 {
			return nil, errors.New("CoinLore candle response contains an invalid UTC daily timestamp")
		}
		if _, duplicate := seen[openTime]; duplicate {
			return nil, errors.New("CoinLore candle response contains a duplicate timestamp")
		}
		seen[openTime] = struct{}{}
		for _, value := range []string{item.Open, item.High, item.Low, item.Close, item.Volume} {
			if _, err := market.ParseDecimal(value); err != nil {
				return nil, errors.New("CoinLore candle response contains an invalid decimal value")
			}
		}
		closeTime := openTime.Add(24 * time.Hour)
		if openTime.Before(startUTC) || !openTime.Before(endUTC) {
			continue
		}
		candles = append(candles, market.ProviderCandle{
			ProviderAssetID: ids[0],
			QuoteCurrency:   "USD",
			Interval:        "1d",
			Open:            item.Open,
			High:            item.High,
			Low:             item.Low,
			Close:           item.Close,
			Volume:          item.Volume,
			OpenTime:        openTime.Format(time.RFC3339Nano),
			CloseTime:       closeTime.Format(time.RFC3339Nano),
		})
	}
	sort.Slice(candles, func(i, j int) bool {
		return candles[i].OpenTime < candles[j].OpenTime
	})
	return candles, nil
}

func (a *Adapter) getJSON(ctx context.Context, path string, query url.Values, destination any) error {
	if err := a.waitForRequest(ctx); err != nil {
		return err
	}
	requestURL, err := url.Parse(providerBaseURL + path)
	if err != nil {
		return errors.New("CoinLore endpoint URL is invalid")
	}
	requestURL.RawQuery = query.Encode()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, requestURL.String(), nil)
	if err != nil {
		return fmt.Errorf("create CoinLore request: %w", err)
	}
	request.Header.Set("Accept", "application/json")
	response, err := a.client.Do(request)
	if err != nil {
		return fmt.Errorf("send CoinLore request: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("CoinLore request returned HTTP %d", response.StatusCode)
	}
	mediaType, _, err := mime.ParseMediaType(response.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		return errors.New("CoinLore response content type is not application/json")
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, maxResponseBytes+1))
	if err != nil {
		return fmt.Errorf("read CoinLore response: %w", err)
	}
	if int64(len(body)) > maxResponseBytes {
		return errors.New("CoinLore response exceeds the maximum allowed size")
	}
	if err := json.Unmarshal(body, destination); err != nil {
		return fmt.Errorf("decode CoinLore response: %w", err)
	}
	return nil
}

func (a *Adapter) waitForRequest(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	a.rateMu.Lock()
	defer a.rateMu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if delay := time.Until(a.nextRequest); delay > 0 && a.minRequestInterval > 0 {
		timer := time.NewTimer(delay)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
		}
	}
	if a.minRequestInterval > 0 {
		a.nextRequest = time.Now().Add(a.minRequestInterval)
	}
	return nil
}

func normalizeIDs(providerAssetIDs []string) ([]string, error) {
	if len(providerAssetIDs) == 0 || len(providerAssetIDs) > maxAssetIDs {
		return nil, errors.New("CoinLore requests require between 1 and 100 provider asset IDs")
	}
	ids := make([]string, 0, len(providerAssetIDs))
	seen := make(map[string]struct{}, len(providerAssetIDs))
	for _, id := range providerAssetIDs {
		if !numericID(id) {
			return nil, errors.New("CoinLore provider asset ID must be numeric")
		}
		if _, exists := seen[id]; exists {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	return ids, nil
}

func numericID(value string) bool {
	if value == "" || len(value) > 20 {
		return false
	}
	for _, char := range value {
		if char < '0' || char > '9' {
			return false
		}
	}
	return true
}
