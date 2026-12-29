package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/goodaarzii/Chirypto/internal/platform/buildinfo"
	"github.com/goodaarzii/Chirypto/internal/platform/config"
	"github.com/goodaarzii/Chirypto/internal/platform/logging"
	"github.com/goodaarzii/Chirypto/internal/platform/runtime"
)

func main() {
	if len(os.Args) == 2 && (os.Args[1] == "--version" || os.Args[1] == "-version") {
		fmt.Println(buildinfo.String())
		return
	}

	if err := run(); err != nil {
		slog.New(slog.NewJSONHandler(os.Stderr, nil)).Error("service stopped", "error_category", logging.SafeErrorCategory(err))
		os.Exit(1)
	}
}

func run() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return runtime.Run(ctx, config.AlertWorker)
}
