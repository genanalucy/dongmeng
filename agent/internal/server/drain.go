package server

import (
	"context"
	"sync"
	"time"
)

const (
	// DrainGrace lets a short face-to-face turn end by itself. DrainLimit is
	// the longest a restart waits in all. Nobody can start a translation
	// meanwhile, and the iOS app keeps retrying a lost connection for 20
	// seconds, so the limit has to stay below that.
	DrainGrace = 6 * time.Second
	DrainLimit = 15 * time.Second
	// drainCutOff is for the goodbye after the limit.
	drainCutOff = time.Second

	restartingCode = "SERVICE_RESTARTING"
	// Released iOS versions reconnect on this text, not on the new code.
	restartingMessage = "translation connection closed before completion"
)

// drainState counts what still has to end before the process may exit.
type drainState struct {
	mu       sync.Mutex
	active   int
	draining chan struct{} // no new translations
	windUp   chan struct{} // finish the current sentence
	cutOff   chan struct{} // stop now
	idle     chan struct{}
}

func newDrainState() *drainState {
	return &drainState{draining: make(chan struct{}), windUp: make(chan struct{}), cutOff: make(chan struct{}), idle: make(chan struct{})}
}

func closed(signal <-chan struct{}) bool {
	select {
	case <-signal:
		return true
	default:
		return false
	}
}

// admit counts a new connection, unless the server is shutting down.
func (d *drainState) admit() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if closed(d.draining) {
		return false
	}
	d.active++
	return true
}

// hold counts work that outlives its connection. Only call it while that
// connection is still counted.
func (d *drainState) hold() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.active++
}

func (d *drainState) release() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.active--
	if d.active == 0 && closed(d.draining) {
		close(d.idle)
	}
}

// Drain refuses new translations and waits for the running ones: until grace
// is over they go on as usual, then each finishes the sentence it is in and
// tells its app to reconnect. When ctx ends the rest is cut off. It reports
// how many were running and whether all of them ended in time. Call it once.
func (s *Server) Drain(ctx context.Context, grace time.Duration) (running int, clean bool) {
	d := s.drain
	d.mu.Lock()
	running = d.active
	close(d.draining)
	if running == 0 {
		close(d.idle)
	}
	d.mu.Unlock()
	timer := time.NewTimer(grace)
	defer timer.Stop()
	select {
	case <-d.idle:
		return running, true
	case <-timer.C:
	case <-ctx.Done():
	}
	close(d.windUp)
	select {
	case <-d.idle:
		return running, true
	case <-ctx.Done():
	}
	close(d.cutOff)
	select {
	case <-d.idle:
	case <-time.After(drainCutOff):
	}
	return running, false
}
