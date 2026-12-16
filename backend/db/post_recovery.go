package db

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/gumert/LemmyScheduler/backend/scheduledposts"
)

const maxListedAttempts = 100

func (s scheduledPostStore) ListAttempts(ctx context.Context, postID int64) ([]scheduledposts.Attempt, error) {
	rows, err := s.pool.Query(ctx, `SELECT id, post_id, title_snapshot, started_at, finished_at, outcome, message
		FROM post_attempts WHERE post_id = $1
		ORDER BY started_at DESC, id DESC LIMIT $2`, postID, maxListedAttempts)
	if err != nil {
		return nil, fmt.Errorf("db: list post attempts: %w", err)
	}
	defer rows.Close()
	attempts := []scheduledposts.Attempt{}
	for rows.Next() {
		var a scheduledposts.Attempt
		var outcome string
		if err := rows.Scan(&a.ID, &a.PostID, &a.Title, &a.StartedAt, &a.FinishedAt, &outcome, &a.Message); err != nil {
			return nil, fmt.Errorf("db: scan post attempt: %w", err)
		}
		a.Outcome = scheduledposts.AttemptOutcome(outcome)
		a.StartedAt = a.StartedAt.UTC()
		if a.FinishedAt != nil {
			finished := a.FinishedAt.UTC()
			a.FinishedAt = &finished
		}
		attempts = append(attempts, a)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("db: list post attempts: %w", err)
	}
	return attempts, nil
}

func (s scheduledPostStore) MarkPosted(ctx context.Context, id int64, lemmyPostURL string, at time.Time) (scheduledposts.ScheduledPost, error) {
	post, err := scanScheduledPost(s.pool.QueryRow(ctx, `UPDATE scheduled_posts SET
		status = 'posted', posted_at = $2, lemmy_post_url = $3, updated_at = $2
		WHERE id = $1 AND status IN ('needs_review', 'failed')
		RETURNING id, title, body, url, community, nsfw, status, scheduled_at, posted_at, lemmy_post_id,
		          lemmy_post_url, created_at, updated_at`, id, at.UTC(), lemmyPostURL))
	post, err = s.recovered(ctx, id, post, err, "mark scheduled post posted")
	if errors.Is(err, errRecoveryNotApplied) {
		return scheduledposts.ScheduledPost{}, scheduledposts.ErrNotRecoverable
	}
	return post, err
}

func (s scheduledPostStore) Reschedule(ctx context.Context, id int64, scheduledAt time.Time) (scheduledposts.ScheduledPost, error) {
	post, err := scanScheduledPost(s.pool.QueryRow(ctx, `UPDATE scheduled_posts SET
		status = 'scheduled', scheduled_at = $2, updated_at = now()
		WHERE id = $1 AND status IN ('needs_review', 'failed') AND $2 > now()
		RETURNING id, title, body, url, community, nsfw, status, scheduled_at, posted_at, lemmy_post_id,
		          lemmy_post_url, created_at, updated_at`, id, scheduledAt.UTC()))
	post, err = s.recovered(ctx, id, post, err, "reschedule scheduled post")
	if errors.Is(err, errRecoveryNotApplied) {
		return scheduledposts.ScheduledPost{}, &scheduledposts.ValidationError{Field: "scheduled_at", Message: "must be in the future"}
	}
	return post, err
}

// errRecoveryNotApplied means the post is recoverable but the write still did
// not apply, which for rescheduling can only be the time check.
var errRecoveryNotApplied = errors.New("db: recovery write not applied")

// recovered turns a no-row result into the reason the guarded write skipped
// the post, and loads image metadata for a successful one.
func (s scheduledPostStore) recovered(ctx context.Context, id int64, post scheduledposts.ScheduledPost, err error, operation string) (scheduledposts.ScheduledPost, error) {
	if errors.Is(err, pgx.ErrNoRows) {
		current, getErr := s.GetScheduledPost(ctx, id)
		if getErr != nil {
			return scheduledposts.ScheduledPost{}, getErr
		}
		if !scheduledposts.CanRecover(current.Status) {
			return scheduledposts.ScheduledPost{}, scheduledposts.ErrNotRecoverable
		}
		return scheduledposts.ScheduledPost{}, errRecoveryNotApplied
	}
	if err != nil {
		return scheduledposts.ScheduledPost{}, fmt.Errorf("db: %s: %w", operation, err)
	}
	posts := []scheduledposts.ScheduledPost{post}
	if err := s.loadImageMetadata(ctx, posts); err != nil {
		return scheduledposts.ScheduledPost{}, err
	}
	return posts[0], nil
}
