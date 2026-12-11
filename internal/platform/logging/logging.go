package logging

import (
	"log/slog"
	"os"

	"github.com/goodaarzii/Chirypto/internal/platform/config"
)

func New(service string, cfg config.Config) *slog.Logger {
	return slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{
		Level: cfg.LogLevel,
	})).With("service", service, "environment", cfg.Environment)
}
