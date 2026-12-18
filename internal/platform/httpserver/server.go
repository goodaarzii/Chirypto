package httpserver

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"time"
)

const gracefulShutdownTimeout = 10 * time.Second

func New(handler http.Handler) *http.Server {
	return &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    1 << 20,
	}
}

func NewWebSocket(handler http.Handler) *http.Server {
	return &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    1 << 20,
	}
}

func Run(ctx context.Context, address string, handler http.Handler, logger *slog.Logger) error {
	return run(ctx, address, New(handler), logger)
}

func RunWebSocket(ctx context.Context, address string, handler http.Handler, logger *slog.Logger) error {
	return run(ctx, address, NewWebSocket(handler), logger)
}

func run(ctx context.Context, address string, server *http.Server, logger *slog.Logger) error {
	listener, err := net.Listen("tcp", address)
	if err != nil {
		return fmt.Errorf("listen HTTP: %w", err)
	}
	return Serve(ctx, listener, server, logger)
}

func Serve(ctx context.Context, listener net.Listener, server *http.Server, logger *slog.Logger) error {
	if logger == nil {
		logger = slog.Default()
	}
	logger.InfoContext(ctx, "HTTP server started", "address", listener.Addr().String())

	serveResult := make(chan error, 1)
	go func() {
		serveResult <- server.Serve(listener)
	}()

	select {
	case err := <-serveResult:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return fmt.Errorf("serve HTTP: %w", err)
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), gracefulShutdownTimeout)
		defer cancel()

		shutdownErr := server.Shutdown(shutdownCtx)
		var closeErr error
		if shutdownErr != nil {
			closeErr = server.Close()
		}
		serveErr := <-serveResult
		if errors.Is(serveErr, http.ErrServerClosed) {
			serveErr = nil
		}
		if shutdownErr != nil {
			shutdownErr = fmt.Errorf("graceful HTTP shutdown: %w", shutdownErr)
		}
		if serveErr != nil {
			serveErr = fmt.Errorf("serve HTTP during shutdown: %w", serveErr)
		}
		if err := errors.Join(shutdownErr, closeErr, serveErr); err != nil {
			return err
		}
		logger.Info("HTTP server stopped")
		return nil
	}
}
