package coinlore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"mime"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/goodaarzii/Chirypto/internal/market"
	"github.com/goodaarzii/Chirypto/internal/market/quota"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
)

const (
	ProviderID          market.ProviderID = "coinlore.v2"
	providerBaseURL                       = "https://api.coinlore.net/api/v2/"
	requestTimeout                        = 10 * time.Second
	minRequestInterval                    = time.Second
	maxResponseBytes                      = 8 << 20
	maxAssetIDs                           = 100
	maxCandleDays                         = 365
	maxHTTPAttempts                       = 3
	initialRetryBackoff                   = 250 * time.Millisecond
	maxRetryBackoff                       = 2 * time.Second
	maxRetryAfterDelay                    = 30 * time.Second
)

type Adapter struct {
	client          *http.Client
	budget          quota.Budget
	clock           func() time.Time
	retryWait       func(context.Context, time.Duration) error
	jitter          func(time.Duration) time.Duration
	breaker         circuitBreaker
	qualityObserver market.QualityObserver
}

var _ market.Provider = (*Adapter)(nil)

func New() *Adapter {
	return NewWithQualityObserver(nil)
}

// NewWithQualityObserver creates an adapter that reports invalid asset records
// to the supplied observer.
func NewWithQualityObserver(observer market.QualityObserver) *Adapter {
	return newAdapter(quota.NewIntervalBudget(minRequestInterval), observer)
}

// NewWithBudget creates an adapter using a caller-owned request budget. Adapters
// share quota only when they receive the same budget instance in this process.
func NewWithBudget(budget quota.Budget) (*Adapter, error) {
	return NewWithBudgetAndQualityObserver(budget, nil)
}

// NewWithBudgetAndQualityObserver creates an adapter with a caller-owned request
// budget and an optional observer for invalid asset records.
func NewWithBudgetAndQualityObserver(budget quota.Budget, observer market.QualityObserver) (*Adapter, error) {
	if budget == nil {
		return nil, errors.New("CoinLore request budget is required")
	}
	return newAdapter(budget, observer), nil
}

func newAdapter(budget quota.Budget, observer market.QualityObserver) *Adapter {
	random := rand.New(rand.NewSource(time.Now().UnixNano()))
	var randomMu sync.Mutex
	return &Adapter{
		client: &http.Client{
			Timeout: requestTimeout,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		budget:          budget,
		clock:           time.Now,
		qualityObserver: observer,
		retryWait:       waitContext,
		jitter: func(maxDelay time.Duration) time.Duration {
			if maxDelay <= 0 {
				return 0
			}
			randomMu.Lock()
			defer randomMu.Unlock()
			return time.Duration(random.Int63n(int64(maxDelay) + 1))
		},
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

// Health returns this adapter's process-local circuit state. It is not durable
// and is not shared with other adapter instances or service replicas.
func (a *Adapter) Health() ProviderHealth {
	return a.breaker.health(a.clock().UTC())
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
			a.recordInvalidProviderAsset()
			continue
		}
		if _, exists := seen[item.ID]; exists {
			return nil, errors.New("CoinLore assets response contains a duplicate provider ID")
		}
		seen[item.ID] = struct{}{}
		asset := market.ProviderAsset{ProviderAssetID: item.ID, Symbol: item.Symbol, Name: item.Name}
		if err := asset.Validate(); err != nil {
			a.recordInvalidProviderAsset()
			continue
		}
		assets = append(assets, asset)
	}
	if len(assets) == 0 {
		return nil, errors.New("CoinLore assets response contains no valid provider assets")
	}
	return assets, nil
}

func (a *Adapter) recordInvalidProviderAsset() {
	if a.qualityObserver != nil {
		a.qualityObserver.RecordMarketDataRejected(ProviderID, market.RejectionInvalidProviderAsset)
	}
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

func (a *Adapter) getJSON(ctx context.Context, path string, query url.Values, destination any) (resultErr error) {
	if ctx == nil {
		return errors.New("CoinLore request context is required")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	requestURL, err := url.Parse(providerBaseURL + path)
	if err != nil {
		return errors.New("CoinLore endpoint URL is invalid")
	}
	requestURL.RawQuery = query.Encode()
	probe, err := a.breaker.allow(a.clock().UTC())
	if err != nil {
		return err
	}
	requestStarted := false
	defer func() {
		if resultErr == nil {
			a.breaker.complete(probe, true, a.clock().UTC())
			return
		}
		if ctx.Err() != nil || !requestStarted {
			a.breaker.abandon(probe)
			return
		}
		a.breaker.complete(probe, false, a.clock().UTC())
	}()

	for attempt := 1; attempt <= maxHTTPAttempts; attempt++ {
		if err := a.budget.Wait(ctx); err != nil {
			return fmt.Errorf("wait for CoinLore request budget: %w", err)
		}
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, requestURL.String(), nil)
		if err != nil {
			return fmt.Errorf("create CoinLore request: %w", err)
		}
		request.Header.Set("Accept", "application/json")
		requestStarted = true
		response, err := a.doRequest(request)
		if err != nil {
			if response != nil && response.Body != nil {
				_ = response.Body.Close()
			}
			if ctx.Err() != nil || attempt == maxHTTPAttempts {
				return fmt.Errorf("send CoinLore request: %w", err)
			}
			delay, _ := a.retryDelay(attempt, "")
			if err := a.retryWait(ctx, delay); err != nil {
				return fmt.Errorf("wait before retrying CoinLore request: %w", err)
			}
			continue
		}
		if response.StatusCode != http.StatusOK {
			statusErr := fmt.Errorf("CoinLore request returned HTTP %d", response.StatusCode)
			retryAfter := response.Header.Get("Retry-After")
			if response.Body != nil {
				_ = response.Body.Close()
			}
			if !retryableStatus(response.StatusCode) || attempt == maxHTTPAttempts {
				return statusErr
			}
			delay, retryAllowed := a.retryDelay(attempt, retryAfter)
			if !retryAllowed {
				return statusErr
			}
			if err := a.retryWait(ctx, delay); err != nil {
				return fmt.Errorf("wait before retrying CoinLore HTTP %d response: %w", response.StatusCode, err)
			}
			continue
		}
		if err := decodeJSONResponse(response, destination); err != nil {
			return err
		}
		return nil
	}
	return errors.New("CoinLore request attempts exhausted")
}

func (a *Adapter) doRequest(request *http.Request) (*http.Response, error) {
	ctx, span := otel.Tracer("github.com/goodaarzii/Chirypto/internal/market/coinlore").Start(
		request.Context(), "CoinLore HTTP request",
		trace.WithSpanKind(trace.SpanKindClient),
		trace.WithAttributes(
			attribute.String("server.address", "api.coinlore.net"),
			attribute.String("http.request.method", http.MethodGet),
			attribute.String("provider.name", "coinlore"),
		),
	)
	defer span.End()
	request = request.WithContext(ctx)
	otel.GetTextMapPropagator().Inject(ctx, propagation.HeaderCarrier(request.Header))
	response, err := a.client.Do(request)
	if err != nil {
		span.SetStatus(codes.Error, "provider request failed")
		return response, err
	}
	span.SetAttributes(attribute.Int("http.response.status_code", response.StatusCode))
	if response.StatusCode >= http.StatusBadRequest {
		span.SetStatus(codes.Error, "provider returned unsuccessful HTTP status")
	}
	return response, nil
}

func retryableStatus(status int) bool {
	return status == http.StatusRequestTimeout || status == http.StatusTooManyRequests || status >= http.StatusInternalServerError && status <= 599
}

func (a *Adapter) retryDelay(attempt int, retryAfter string) (time.Duration, bool) {
	if retryAfter != "" {
		if delay, valid := parseRetryAfter(retryAfter, a.clock()); valid {
			return delay, delay <= maxRetryAfterDelay
		}
	}

	backoff := initialRetryBackoff
	for retry := 1; retry < attempt && backoff < maxRetryBackoff; retry++ {
		backoff *= 2
		if backoff > maxRetryBackoff {
			backoff = maxRetryBackoff
		}
	}
	delay := a.jitter(backoff)
	if delay < 0 {
		delay = 0
	}
	if delay > backoff {
		delay = backoff
	}
	return delay, true
}

func parseRetryAfter(value string, now time.Time) (time.Duration, bool) {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0, false
	}
	secondsOnly := true
	for _, char := range value {
		if char < '0' || char > '9' {
			secondsOnly = false
			break
		}
	}
	if secondsOnly {
		seconds, err := strconv.ParseUint(value, 10, 64)
		if err != nil || seconds > uint64(maxRetryAfterDelay/time.Second) {
			return maxRetryAfterDelay + time.Nanosecond, true
		}
		return time.Duration(seconds) * time.Second, true
	}
	retryAt, err := http.ParseTime(value)
	if err != nil {
		return 0, false
	}
	delay := retryAt.Sub(now)
	if delay < 0 {
		delay = 0
	}
	return delay, true
}

func waitContext(ctx context.Context, delay time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if delay <= 0 {
		return nil
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func decodeJSONResponse(response *http.Response, destination any) error {
	if response.Body == nil {
		return errors.New("CoinLore response body is empty")
	}
	defer response.Body.Close()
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
