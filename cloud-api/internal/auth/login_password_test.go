package auth

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/dngmeng/cloud-api/internal/domain"
)

func TestVerifyLoginPassword(t *testing.T) {
	hash, err := HashPassword("Aa123456")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if ok, err := VerifyLoginPassword(ctx, hash, "Aa123456"); err != nil || !ok {
		t.Fatalf("right password: %v %v", ok, err)
	}
	if ok, err := VerifyLoginPassword(ctx, hash, "Wrong123"); err != nil || ok {
		t.Fatalf("wrong password: %v %v", ok, err)
	}
	// Not even the password of the stand-in hash opens an account without one.
	for _, absent := range []string{"", domain.EmailCodeAccountPasswordHash} {
		started := time.Now()
		if ok, err := VerifyLoginPassword(ctx, absent, "Absent-account-1"); err != nil || ok {
			t.Fatalf("no usable password: %v %v", ok, err)
		}
		if time.Since(started) < 5*time.Millisecond {
			t.Fatal("the answer came too fast to hide that there is no password")
		}
	}
}

func TestVerifyLoginPasswordWaitsForItsTurn(t *testing.T) {
	for range cap(loginChecks) {
		loginChecks <- struct{}{}
	}
	defer func() {
		for range cap(loginChecks) {
			<-loginChecks
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, err := VerifyLoginPassword(ctx, "", "x"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v", err)
	}
}
