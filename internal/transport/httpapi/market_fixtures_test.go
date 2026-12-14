package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestMarketFixturesEndpointReturnsSyntheticCanonicalSnapshot(t *testing.T) {
	clock := func() time.Time { return time.Date(2026, 1, 1, 0, 11, 0, 0, time.UTC) }
	mux := http.NewServeMux()
	NewMarketFixturesHandler(clock).RegisterRoutes(mux)
	request := httptest.NewRequest(http.MethodGet, "/dev/marketdata/fixtures", nil)
	response := httptest.NewRecorder()
	mux.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", response.Code, response.Body.String())
	}
	var result marketFixturesResponse
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatalf("decode fixture response: %v", err)
	}
	if !result.Provider.Synthetic || result.Provider.ID != "fixture.v1" || len(result.Assets) != 3 || len(result.Mappings) != 4 || len(result.Quotes) != 3 || len(result.Candles) != 3 {
		t.Fatalf("fixture response shape is incomplete: provider=%+v assets=%d mappings=%d quotes=%d candles=%d", result.Provider, len(result.Assets), len(result.Mappings), len(result.Quotes), len(result.Candles))
	}
	if result.Assets[1].Symbol != result.Assets[2].Symbol || result.Assets[1].ID == result.Assets[2].ID {
		t.Fatalf("duplicate symbols were merged: %+v / %+v", result.Assets[1], result.Assets[2])
	}
	if result.Mappings[3].Status != "pending_review" || result.Quotes[0].Freshness != "stale" {
		t.Fatalf("unresolved mapping or fixture freshness missing: mapping=%+v quote=%+v", result.Mappings[3], result.Quotes[0])
	}
	if result.Candles[0].Freshness != "delayed" {
		t.Fatalf("candle freshness = %q, want delayed at the 10-minute boundary", result.Candles[0].Freshness)
	}
}

func TestMarketFixturesEndpointRejectsMethodsAndQueryParameters(t *testing.T) {
	mux := http.NewServeMux()
	NewMarketFixturesHandler(nil).RegisterRoutes(mux)
	for _, test := range []struct {
		method string
		url    string
		want   int
	}{
		{method: http.MethodPost, url: "/dev/marketdata/fixtures", want: http.StatusMethodNotAllowed},
		{method: http.MethodGet, url: "/dev/marketdata/fixtures?provider_url=http://example.invalid", want: http.StatusBadRequest},
	} {
		request := httptest.NewRequest(test.method, test.url, nil)
		response := httptest.NewRecorder()
		mux.ServeHTTP(response, request)
		if response.Code != test.want {
			t.Errorf("%s %s status = %d, want %d", test.method, test.url, response.Code, test.want)
		}
	}
}
