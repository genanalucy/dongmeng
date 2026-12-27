package server

import (
	"sync"
	"time"
)

const (
	// seatHold keeps the place of somebody whose connection just ended: each
	// face-to-face turn is a connection of its own, and the iOS app tries for
	// 20 seconds to get a lost one back. Newcomers must not push them out.
	seatHold = 30 * time.Second

	serverBusyCode = "SERVER_BUSY"
	// Released apps show an unknown code with its message as it is.
	serverBusyMessage = "使用的人太多，请稍后再试"
)

// seats limits how many devices translate at the same time on this server.
// Whoever has a seat keeps it, however full it gets.
type seats struct {
	mu    sync.Mutex
	limit int // 0 means no limit
	taken map[string]*seat
}

type seat struct {
	connections int
	heldUntil   time.Time
}

func newSeats(limit int) *seats {
	return &seats{limit: limit, taken: make(map[string]*seat)}
}

// take gives device a seat, or another connection on the one it has. count is
// how many seats are taken afterwards.
func (s *seats) take(device string, now time.Time) (count int, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for key, other := range s.taken {
		if other.connections == 0 && !now.Before(other.heldUntil) {
			delete(s.taken, key)
		}
	}
	mine := s.taken[device]
	if mine == nil {
		if s.limit > 0 && len(s.taken) >= s.limit {
			return len(s.taken), false
		}
		mine = &seat{}
		s.taken[device] = mine
	}
	mine.connections++
	return len(s.taken), true
}

// leave ends one connection. The seat is only held for a device that really
// translated.
func (s *seats) leave(device string, now time.Time, translated bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	mine := s.taken[device]
	mine.connections--
	if translated {
		mine.heldUntil = now.Add(seatHold)
	}
	if mine.connections == 0 && !now.Before(mine.heldUntil) {
		delete(s.taken, device)
	}
}
