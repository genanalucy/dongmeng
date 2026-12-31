package auth

import (
	"testing"
	"time"
)

func TestPasswordHashingWaitsForAFreePlace(t *testing.T) {
	for range cap(hashing) {
		hashing <- struct{}{}
	}
	done := make(chan error, 1)
	go func() {
		_, err := HashPassword("a-Long-enough-Passw0rd")
		done <- err
	}()
	select {
	case <-done:
		t.Fatal("a password was hashed beyond the limit")
	case <-time.After(300 * time.Millisecond):
	}
	for range cap(hashing) {
		<-hashing
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if len(hashing) != 0 {
		t.Fatal("a finished hash kept its place")
	}
}
