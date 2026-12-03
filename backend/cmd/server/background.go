package main

import (
	"context"
	"time"

	"github.com/gumert/LemmyScheduler/backend/lemmyaccount"
	"github.com/gumert/LemmyScheduler/backend/lemmyclient"
	"github.com/gumert/LemmyScheduler/backend/scheduler"
)

// watchOwnership checks the publisher's connection every second so a lost
// session surfaces on owner.Lost. The returned stop function waits for the
// watcher to exit and is safe to call more than once.
func watchOwnership(owner publisher) (stop func()) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				checkCtx, cancelCheck := context.WithTimeout(context.Background(), 2*time.Second)
				err := owner.Check(checkCtx)
				cancelCheck()
				if err != nil {
					return
				}
			}
		}
	}()
	return func() {
		cancel()
		<-done
	}
}

// startScheduler runs the scheduler on its own goroutine. stop lets an
// in-flight attempt finish and be recorded, then waits for the scheduler to
// exit. abort cancels an in-flight attempt without recording it, and is called
// when publisher ownership is lost. Both are safe to call more than once.
func startScheduler(owner publisher, accounts lemmyaccount.Store, config scheduler.Config, heartbeat *scheduler.Heartbeat) (stop, abort func()) {
	stopCtx, cancelStop := context.WithCancel(context.Background())
	abortCtx, cancelAbort := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		// A separate client from the API's; each re-logs in if the account changes.
		scheduler.New(owner, accounts, lemmyclient.New(accounts, nil), config, heartbeat).Run(stopCtx, abortCtx)
	}()
	return func() {
		cancelStop()
		<-done
	}, cancelAbort
}
