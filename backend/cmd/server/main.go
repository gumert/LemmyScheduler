package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/gumert/LemmyScheduler/backend/scheduler"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := run(ctx, listenAddr(os.Getenv), os.Getenv, realDeps())
	stop()
	if err != nil {
		log.Fatal(err)
	}
}

// databaseURL returns the required DATABASE_URL. There is deliberately no
// default: a silent fallback to localhost could point a deployment at the
// wrong database.
func databaseURL(getenv func(string) string) (string, error) {
	dsn := getenv("DATABASE_URL")
	if dsn == "" {
		return "", errors.New("DATABASE_URL is not set")
	}
	return dsn, nil
}

// run migrates the database, connects to it, then serves HTTP on addr until
// ctx is cancelled, then drains in-flight requests and closes the database
// before returning. The server only starts listening after migrations succeed,
// so a passing readiness probe implies the schema is current. It returns nil
// on a clean shutdown.
func run(ctx context.Context, addr string, getenv func(string) string, d deps) (runErr error) {
	dsn, err := databaseURL(getenv)
	if err != nil {
		return err
	}
	schedulerConfig, err := scheduler.ConfigFromEnv(getenv)
	if err != nil {
		return err
	}
	if err := d.migrate(ctx, dsn); err != nil {
		return fmt.Errorf("migrate database: %w", err)
	}
	st, err := d.open(ctx, dsn)
	if err != nil {
		return fmt.Errorf("open database: %w", err)
	}
	// Deferred so the store closes after srv.Shutdown has drained requests, and
	// also when the server fails to start.
	defer st.Close()

	owner, err := st.AcquirePublisher(ctx)
	if err != nil {
		return fmt.Errorf("acquire publisher ownership: %w", err)
	}
	defer func() {
		if err := owner.Close(); err != nil {
			if runErr == nil {
				runErr = fmt.Errorf("release publisher ownership: %w", err)
			} else {
				log.Printf("release publisher ownership: %v", err)
			}
		}
	}()
	recovered, err := owner.RecoverInterrupted(ctx, time.Now().UTC())
	if err != nil {
		return fmt.Errorf("recover interrupted posts: %w", err)
	}
	if len(recovered) > 0 {
		log.Printf("recovered %d interrupted post(s), ids=%v", len(recovered), recovered)
	}

	heartbeat := &scheduler.Heartbeat{}
	srv := newServer(addr, getenv, st.ScheduledPosts(), st.Images(), st.LemmyAccount(), heartbeat)

	errCh := make(chan error, 1)
	go func() {
		log.Printf("backend listening on %s", addr)
		errCh <- srv.ListenAndServe()
	}()

	stopMonitor := watchOwnership(owner)
	defer stopMonitor()

	// The scheduler is drained before the monitor stops and before ownership
	// and the database are released (deferred calls run last to first).
	stopScheduler, abort := startScheduler(owner, st.LemmyAccount(), schedulerConfig, heartbeat)
	defer func() {
		stopScheduler()
		abort()
	}()

	select {
	case err := <-errCh:
		return err
	case err := <-owner.Lost():
		abort()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if shutdownErr := srv.Shutdown(shutdownCtx); shutdownErr != nil {
			stopMonitor()
			return fmt.Errorf("publisher ownership lost (%v); server shutdown: %w", err, shutdownErr)
		}
		stopMonitor()
		return fmt.Errorf("publisher ownership lost: %w", err)
	case <-ctx.Done():
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	shutdownErr := srv.Shutdown(shutdownCtx)
	stopMonitor()
	select {
	case err := <-owner.Lost():
		return fmt.Errorf("publisher ownership lost during shutdown: %w", err)
	default:
	}
	return shutdownErr
}

// listenAddr resolves the backend's listen address from the LISTEN_ADDR
// environment variable, falling back to a sensible local default when it is
// unset or empty. The getenv function is injected so the fallback behavior
// can be tested without mutating process-wide environment state.
func listenAddr(getenv func(string) string) string {
	if addr := getenv("LISTEN_ADDR"); addr != "" {
		return addr
	}
	return ":8080"
}
