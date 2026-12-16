package db

import (
	"errors"
	"testing"
	"time"

	"github.com/gumert/LemmyScheduler/backend/scheduledposts"
)

// SAFETY TEST: recovery actions only act on needs_review or failed posts, never produce posting, and a
// reschedule must be in the future so the normal claim gates decide when it is published.
func TestPostRecoveryPostgres(t *testing.T) {
	ctx, _, pool := publisherTestDB(t)
	store := NewScheduledPostStore(pool)
	now := time.Now().UTC().Truncate(time.Microsecond)
	future := now.Add(time.Hour)

	review := insertSafetyPost(t, ctx, pool, "review", scheduledposts.StatusNeedsReview, nil, "")
	rescheduled, err := store.Reschedule(ctx, review, future)
	if err != nil || rescheduled.Status != scheduledposts.StatusScheduled || !rescheduled.ScheduledAt.Equal(future) {
		t.Fatalf("reschedule: %+v %v", rescheduled, err)
	}

	stale := insertSafetyPost(t, ctx, pool, "stale", scheduledposts.StatusNeedsReview, nil, "")
	if _, err := store.Reschedule(ctx, stale, now.Add(-time.Minute)); err == nil {
		t.Fatal("reschedule into the past succeeded")
	}
	posted, err := store.MarkPosted(ctx, stale, "https://lemmy.test/post/9", now)
	if err != nil || posted.Status != scheduledposts.StatusPosted || posted.LemmyPostURL != "https://lemmy.test/post/9" || posted.PostedAt == nil {
		t.Fatalf("mark posted: %+v %v", posted, err)
	}

	// Posts the scheduler owns or the user is still editing cannot be recovered.
	for _, status := range []scheduledposts.Status{
		scheduledposts.StatusDraft, scheduledposts.StatusScheduled, scheduledposts.StatusPaused,
		scheduledposts.StatusPosting, scheduledposts.StatusPosted,
	} {
		at := &future
		if status == scheduledposts.StatusDraft || status == scheduledposts.StatusPosting || status == scheduledposts.StatusPosted {
			at = nil
		}
		id := insertSafetyPost(t, ctx, pool, string(status), status, at, "")
		if _, err := store.MarkPosted(ctx, id, "", now); !errors.Is(err, scheduledposts.ErrNotRecoverable) {
			t.Errorf("mark posted from %s: %v", status, err)
		}
		if _, err := store.Reschedule(ctx, id, future.Add(time.Hour)); !errors.Is(err, scheduledposts.ErrNotRecoverable) {
			t.Errorf("reschedule from %s: %v", status, err)
		}
	}
	if _, err := store.MarkPosted(ctx, 999999, "", now); !errors.Is(err, scheduledposts.ErrNotFound) {
		t.Errorf("mark posted missing: %v", err)
	}

	insertStartedAttempt(t, ctx, pool, review, "review", now.Add(-2*time.Hour))
	insertStartedAttempt(t, ctx, pool, stale, "stale", now.Add(-time.Hour))
	attempts, err := store.ListAttempts(ctx, review)
	if err != nil || len(attempts) != 1 || attempts[0].PostID != review || attempts[0].Outcome != scheduledposts.AttemptStarted {
		t.Fatalf("attempts: %+v %v", attempts, err)
	}
}
