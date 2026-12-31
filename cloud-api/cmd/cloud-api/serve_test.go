package main

import (
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"testing"
	"time"
)

// startServer runs a handler the way run does and returns its address, the stop signal
// and the result of serving.
func startServer(t *testing.T, grace time.Duration, handler http.HandlerFunc) (string, context.CancelFunc, <-chan error) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(context.Background())
	t.Cleanup(stop)
	done := make(chan error, 1)
	go func() {
		done <- serve(ctx, &http.Server{Handler: handler}, listener, grace, slog.New(slog.DiscardHandler))
	}()
	return "http://" + listener.Addr().String(), stop, done
}

// A restart lets a request that is being answered finish: it may be saving
// somebody's sentences.
func TestRequestsFinishWhenTheServerStops(t *testing.T) {
	started := make(chan struct{})
	url, stop, done := startServer(t, 5*time.Second, func(w http.ResponseWriter, r *http.Request) {
		close(started)
		select {
		case <-time.After(300 * time.Millisecond):
			_, _ = io.WriteString(w, "saved")
		case <-r.Context().Done():
			http.Error(w, "cancelled", http.StatusInternalServerError)
		}
	})
	answer := make(chan string, 1)
	go func() {
		response, err := http.Get(url)
		if err != nil {
			answer <- err.Error()
			return
		}
		defer response.Body.Close()
		body, _ := io.ReadAll(response.Body)
		answer <- string(body)
	}()
	<-started
	stop()
	if got := <-answer; got != "saved" {
		t.Errorf("the request in progress got %q", got)
	}
	if err := <-done; err != nil {
		t.Errorf("serve: %v", err)
	}
}

// One that never ends does not keep the server from stopping, and is told.
func TestAStuckRequestDoesNotHoldTheServer(t *testing.T) {
	started, cancelled := make(chan struct{}), make(chan struct{})
	url, stop, done := startServer(t, 100*time.Millisecond, func(_ http.ResponseWriter, r *http.Request) {
		close(started)
		<-r.Context().Done()
		close(cancelled)
	})
	go func() {
		if response, err := http.Get(url); err == nil {
			_ = response.Body.Close()
		}
	}()
	<-started
	stop()
	select {
	case err := <-done:
		if err == nil {
			t.Error("the timeout was not reported")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the server did not stop")
	}
	select {
	case <-cancelled:
	case <-time.After(time.Second):
		t.Error("the request was never cancelled")
	}
}
