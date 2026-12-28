package main

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"time"
)

// serve answers requests until ctx ends. It then takes no new ones and gives
// those in progress up to grace to finish, so a restart does not fail a
// request that is just saving something. Only after that are they cancelled.
func serve(ctx context.Context, server *http.Server, listener net.Listener, grace time.Duration, logger *slog.Logger) error {
	// Not ctx itself: every request would be cancelled the moment it ends.
	requests, cancelRequests := context.WithCancel(context.WithoutCancel(ctx))
	defer cancelRequests()
	server.BaseContext = func(net.Listener) context.Context { return requests }

	serveErrors := make(chan error, 1)
	go func() { serveErrors <- server.Serve(listener) }()

	select {
	case err := <-serveErrors:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
	}
	began := time.Now()
	deadline, cancel := context.WithTimeout(context.Background(), grace)
	defer cancel()
	if err := server.Shutdown(deadline); err != nil {
		cancelRequests()
		_ = server.Close()
		return errors.New("graceful shutdown timed out")
	}
	logger.Info("cloud-api finished its requests", "waited_ms", time.Since(began).Milliseconds())
	return nil
}
