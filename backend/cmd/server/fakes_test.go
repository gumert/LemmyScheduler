package main

import (
	"context"
	"time"

	"github.com/gumert/LemmyScheduler/backend/lemmyaccount"
	"github.com/gumert/LemmyScheduler/backend/scheduledposts"
)

// noEnv is a getenv that reports every variable as unset.
func noEnv(string) string { return "" }

const testDatabaseURL = "postgres://fake@127.0.0.1:1/fake"

// testEnv is a getenv with DATABASE_URL set, the only required variable.
func testEnv(key string) string {
	if key == "DATABASE_URL" {
		return testDatabaseURL
	}
	return ""
}

// fakeStore is a fake of the store interface (the opened database). It records
// its calls on the shared fakeDeps.
type fakeStore struct{ f *fakeDeps }

func (s fakeStore) Close() {
	s.f.calls = append(s.f.calls, "close")
	if s.f.onClose != nil {
		s.f.onClose()
	}
}

func (fakeStore) ScheduledPosts() scheduledposts.Store { return nil }
func (fakeStore) Images() scheduledposts.ImageStore    { return nil }
func (fakeStore) LemmyAccount() lemmyaccount.Store     { return nil }
func (s fakeStore) AcquirePublisher(context.Context) (publisher, error) {
	s.f.calls = append(s.f.calls, "publisher")
	if s.f.acquireErr != nil {
		return nil, s.f.acquireErr
	}
	return fakePublisher{f: s.f, lost: make(chan error)}, nil
}

// fakePublisher is a fake of the publisher interface (the exclusive database
// connection that owns the scheduler). Check can simulate losing ownership.
type fakePublisher struct {
	f    *fakeDeps
	lost chan error
}

func (p fakePublisher) ClaimDue(context.Context, time.Time) (scheduledposts.ClaimedPost, bool, error) {
	return scheduledposts.ClaimedPost{}, false, nil
}
func (p fakePublisher) GetClaimedImage(context.Context, int64, int64) (scheduledposts.Image, error) {
	return scheduledposts.Image{}, scheduledposts.ErrImageNotFound
}
func (p fakePublisher) FinalizeAttempt(context.Context, scheduledposts.FinalizeAttempt) error {
	return nil
}
func (p fakePublisher) OverdueScheduled(context.Context, time.Time) (scheduledposts.Overdue, error) {
	return scheduledposts.Overdue{}, nil
}
func (p fakePublisher) LastAttemptFinishedAt(context.Context) (time.Time, bool, error) {
	return time.Time{}, false, nil
}
func (p fakePublisher) ShiftSchedule(context.Context, time.Time, int, string) ([]int64, error) {
	return nil, nil
}
func (p fakePublisher) RecoverInterrupted(context.Context, time.Time) ([]int64, error) {
	p.f.calls = append(p.f.calls, "recover")
	return nil, nil
}
func (p fakePublisher) Check(context.Context) error {
	if p.f.checkErr != nil {
		p.lost <- p.f.checkErr
		close(p.lost)
		return p.f.checkErr
	}
	return nil
}
func (p fakePublisher) Lost() <-chan error { return p.lost }
func (p fakePublisher) Close() error {
	p.f.calls = append(p.f.calls, "publisher-close")
	return nil
}

// fakeDeps is a fake of deps (migrate and open). It records the order of calls and the URLs they received. run calls
// every method on its own goroutine, so tests read the fields only after run
// has returned.
type fakeDeps struct {
	calls      []string
	migrateURL string
	openURL    string
	migrateErr error
	openErr    error
	acquireErr error
	checkErr   error
	onMigrate  func()
	onOpen     func()
	onClose    func()
}

func (f *fakeDeps) deps() deps {
	return deps{
		migrate: func(_ context.Context, url string) error {
			f.calls = append(f.calls, "migrate")
			f.migrateURL = url
			if f.onMigrate != nil {
				f.onMigrate()
			}
			return f.migrateErr
		},
		open: func(_ context.Context, url string) (store, error) {
			f.calls = append(f.calls, "open")
			f.openURL = url
			if f.onOpen != nil {
				f.onOpen()
			}
			if f.openErr != nil {
				return nil, f.openErr
			}
			return fakeStore{f}, nil
		},
	}
}
