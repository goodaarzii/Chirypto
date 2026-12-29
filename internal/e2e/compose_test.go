package e2e

import (
	"encoding/json"
	"io"
	"math/big"
	"mime"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

const responseBodyLimit = 64 * 1024

func TestComposeBackendMarketDataSmoke(t *testing.T) {
	if os.Getenv("CHIRYPTO_E2E_RUN") != "1" {
		t.Skip("requires the Compose E2E network and seeded local market database")
	}

	client := &http.Client{Timeout: 5 * time.Second}
	assertReady(t, client, "http://marketdata:8081/health/ready")
	assertReady(t, client, "http://api:8080/health/ready")

	var assets struct {
		Assets []struct {
			ID     string `json:"id"`
			Symbol string `json:"symbol"`
			Name   string `json:"name"`
		} `json:"assets"`
		TotalCount uint64 `json:"total_count"`
	}
	getJSON(t, client, "http://api:8080/api/v1/market/assets?search=BTC&limit=10&offset=0", &assets)
	if assets.TotalCount != 1 || len(assets.Assets) != 1 {
		t.Fatalf("seeded BTC asset page = %+v, want exactly one result", assets)
	}
	asset := assets.Assets[0]
	if asset.ID != "d3e0a000-0000-4000-8000-000000000001" || asset.Symbol != "BTC" || asset.Name != "Bitcoin Sample" {
		t.Fatalf("seeded asset = %+v, want the synthetic BTC fixture", asset)
	}

	var quote struct {
		Quote struct {
			AssetID       string `json:"asset_id"`
			QuoteCurrency string `json:"quote_currency"`
			Price         string `json:"price"`
			ProviderID    string `json:"provider_id"`
			Freshness     string `json:"freshness"`
		} `json:"quote"`
	}
	getJSON(t, client, "http://api:8080/api/v1/market/assets/"+asset.ID+"/quote?quote_currency=USD", &quote)
	price, ok := new(big.Rat).SetString(quote.Quote.Price)
	if quote.Quote.AssetID != asset.ID || quote.Quote.QuoteCurrency != "USD" ||
		quote.Quote.ProviderID != "demo.seed.v1" || !ok || price.Cmp(big.NewRat(69000, 1)) != 0 {
		t.Fatalf("seeded BTC quote = %+v, want exact synthetic USD quote 69000 from demo.seed.v1", quote.Quote)
	}
}

func assertReady(t *testing.T, client *http.Client, endpoint string) {
	t.Helper()
	response, err := client.Get(endpoint)
	if err != nil {
		t.Fatalf("GET %s: %v", endpoint, err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(response.Body, responseBodyLimit))
		t.Fatalf("GET %s status = %d, want 200: %s", endpoint, response.StatusCode, strings.TrimSpace(string(body)))
	}
}

func getJSON(t *testing.T, client *http.Client, endpoint string, target any) {
	t.Helper()
	response, err := client.Get(endpoint)
	if err != nil {
		t.Fatalf("GET %s: %v", endpoint, err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(response.Body, responseBodyLimit))
		t.Fatalf("GET %s status = %d, want 200: %s", endpoint, response.StatusCode, strings.TrimSpace(string(body)))
	}
	contentType, _, err := mime.ParseMediaType(response.Header.Get("Content-Type"))
	if err != nil || contentType != "application/json" {
		t.Fatalf("GET %s content type = %q, want application/json", endpoint, response.Header.Get("Content-Type"))
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, responseBodyLimit)).Decode(target); err != nil {
		t.Fatalf("decode response from %s: %v", endpoint, err)
	}
}
