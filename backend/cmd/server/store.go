package main

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/gumert/LemmyScheduler/backend/db"
	"github.com/gumert/LemmyScheduler/backend/lemmyaccount"
	"github.com/gumert/LemmyScheduler/backend/scheduledposts"
	"github.com/gumert/LemmyScheduler/backend/scheduler"
)

// store is the part of the database connection the server manages. It is an
// interface so tests can substitute a fake.
type store interface {
	Close()
	AcquirePublisher(context.Context) (publisher, error)
	ScheduledPosts() scheduledposts.Store
	Images() scheduledposts.ImageStore
	LemmyAccount() lemmyaccount.Store
}

type publisher interface {
	scheduler.Store
	RecoverInterrupted(context.Context, time.Time) ([]int64, error)
	Check(context.Context) error
	Lost() <-chan error
	Close() error
}

type openedStore struct {
	pool           *pgxpool.Pool
	scheduledPosts scheduledposts.Store
	images         scheduledposts.ImageStore
	lemmyAccount   lemmyaccount.Store
}

func (s openedStore) Close() {
	s.pool.Close()
}

func (s openedStore) AcquirePublisher(ctx context.Context) (publisher, error) {
	return db.AcquirePublisher(ctx, s.pool)
}

func (s openedStore) ScheduledPosts() scheduledposts.Store {
	return s.scheduledPosts
}

func (s openedStore) Images() scheduledposts.ImageStore {
	return s.images
}

func (s openedStore) LemmyAccount() lemmyaccount.Store {
	return s.lemmyAccount
}

// deps are the database operations run needs, injected so tests can fake them.
type deps struct {
	// migrate brings the schema up to date.
	migrate func(ctx context.Context, databaseURL string) error
	// open connects to the database and verifies the connection.
	open func(ctx context.Context, databaseURL string) (store, error)
}

// realDeps wires in the real golang-migrate and pgx implementations.
func realDeps() deps {
	return deps{
		migrate: db.Migrate,
		open: func(ctx context.Context, databaseURL string) (store, error) {
			pool, err := db.Open(ctx, databaseURL)
			if err != nil {
				// Return an untyped nil, not a nil *pgxpool.Pool in a non-nil interface.
				return nil, err
			}
			return openedStore{pool: pool, scheduledPosts: db.NewScheduledPostStore(pool), images: db.NewImageStore(pool), lemmyAccount: db.NewLemmyAccountStore(pool)}, nil
		},
	}
}
