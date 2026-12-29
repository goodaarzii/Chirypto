package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestCheck(t *testing.T) {
	tests := []struct {
		name       string
		statusCode int
		wantErr    bool
	}{
		{name: "ready", statusCode: http.StatusOK},
		{name: "not ready", statusCode: http.StatusServiceUnavailable, wantErr: true},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
				writer.WriteHeader(test.statusCode)
			}))
			defer server.Close()

			err := check(context.Background(), server.URL)
			if (err != nil) != test.wantErr {
				t.Fatalf("check() error = %v, wantErr %t", err, test.wantErr)
			}
		})
	}
}

func TestCheckRejectsInvalidEndpoint(t *testing.T) {
	if err := check(context.Background(), "://invalid"); err == nil {
		t.Fatal("check() error = nil, want invalid endpoint error")
	}
}
