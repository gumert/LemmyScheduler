package main

import (
	"context"
	"testing"
	"time"
)

func TestRunShutsDownWhenContextCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- run(ctx, "127.0.0.1:0", testEnv, (&fakeDeps{}).deps()) }()

	cancel()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("run() = %v, want nil", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("run() did not return after context cancellation")
	}
}

func TestListenAddrDefaultsWhenUnset(t *testing.T) {
	got := listenAddr(func(string) string { return "" })
	if want := ":8080"; got != want {
		t.Fatalf("listenAddr() = %q, want %q", got, want)
	}
}

func TestListenAddrUsesEnvOverride(t *testing.T) {
	getenv := func(key string) string {
		if key == "LISTEN_ADDR" {
			return ":9090"
		}
		return ""
	}

	got := listenAddr(getenv)
	if want := ":9090"; got != want {
		t.Fatalf("listenAddr() = %q, want %q", got, want)
	}
}
