package db

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/gumert/LemmyScheduler/backend/internal/scheduledposts"
)

// OverdueScheduled reports the scheduled posts ClaimDue would consider at now.
func (p *Publisher) OverdueScheduled(ctx context.Context, now time.Time) (scheduledposts.Overdue, error) {
	if err := p.lock(ctx); err != nil {
		return scheduledposts.Overdue{}, err
	}
	defer p.unlock()

	var overdue scheduledposts.Overdue
	var oldestID pgtype.Int8
	var oldestAt pgtype.Timestamptz
	err := p.conn.QueryRow(ctx, `SELECT
			(SELECT count(*) FROM scheduled_posts WHERE status = 'scheduled' AND scheduled_at <= $1),
			oldest.id, oldest.scheduled_at
		FROM (SELECT 1) AS one LEFT JOIN LATERAL (
			SELECT id, scheduled_at FROM scheduled_posts WHERE status = 'scheduled' AND scheduled_at <= $1
			ORDER BY scheduled_at, id LIMIT 1) AS oldest ON true`, now.UTC()).
		Scan(&overdue.Count, &oldestID, &oldestAt)
	if err != nil {
		return scheduledposts.Overdue{}, fmt.Errorf("db: read overdue posts: %w", err)
	}
	if oldestID.Valid {
		overdue.OldestID, overdue.OldestAt = oldestID.Int64, oldestAt.Time.UTC()
	}
	return overdue, nil
}

// LastAttemptFinishedAt returns when the most recent attempt of any outcome
// finished, and false when no attempt has finished yet.
func (p *Publisher) LastAttemptFinishedAt(ctx context.Context) (time.Time, bool, error) {
	if err := p.lock(ctx); err != nil {
		return time.Time{}, false, err
	}
	defer p.unlock()

	var finished pgtype.Timestamptz
	err := p.conn.QueryRow(ctx, `SELECT max(finished_at) FROM post_attempts`).Scan(&finished)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return time.Time{}, false, fmt.Errorf("db: read last attempt: %w", err)
	}
	return finished.Time.UTC(), finished.Valid, nil
}

// ShiftSchedule moves every scheduled or paused post at or after from forward
// by whole calendar days in the named IANA zone, so wall-clock times survive
// daylight saving changes. It is a single statement, so the shift is all or
// nothing. It returns the ids it moved.
func (p *Publisher) ShiftSchedule(ctx context.Context, from time.Time, days int, zone string) ([]int64, error) {
	if days <= 0 {
		return nil, errors.New("db: shift must be at least one day")
	}
	if err := p.lock(ctx); err != nil {
		return nil, err
	}
	defer p.unlock()

	ids, err := scanIDs(p.conn.Query(ctx, `UPDATE scheduled_posts
		SET scheduled_at = ((scheduled_at AT TIME ZONE $3) + $2::int * interval '1 day') AT TIME ZONE $3,
			updated_at = now()
		WHERE status IN ('scheduled', 'paused') AND scheduled_at >= $1
		RETURNING id`, from.UTC(), days, zone))
	if err != nil {
		return nil, fmt.Errorf("db: shift schedule: %w", err)
	}
	return ids, nil
}
