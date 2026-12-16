// Package scheduler publishes due text and link posts, one at a time.
//
// Safety first: it prefers missing a post over duplicating one. Every gate runs
// before a post is claimed, each post gets exactly one create-post request, and
// any outcome other than a confirmed success needs human review. Nothing here
// ever retries or reschedules a post automatically.
package scheduler

import (
	"context"
	"errors"
	"log"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/gumert/LemmyScheduler/backend/lemmyaccount"
	"github.com/gumert/LemmyScheduler/backend/lemmyclient"
	"github.com/gumert/LemmyScheduler/backend/scheduledposts"
)

const (
	// TickInterval is how often the loop looks for work.
	TickInterval = 30 * time.Second
	// MinGap is the least time between the end of one attempt and the start of the next.
	MinGap = 10 * time.Minute
)

// Store is the database side of the scheduler. The publisher-ownership
// session implements it.
type Store interface {
	scheduledposts.SchedulerStore
	OverdueScheduled(ctx context.Context, now time.Time) (scheduledposts.Overdue, error)
	LastAttemptFinishedAt(ctx context.Context) (time.Time, bool, error)
	ShiftSchedule(ctx context.Context, from time.Time, days int, zone string) ([]int64, error)
}

// Accounts is the part of lemmyaccount.Store the scheduler uses.
type Accounts interface {
	Get(ctx context.Context) (lemmyaccount.Status, error)
	SetQueuePausedUntil(ctx context.Context, until time.Time) error
}

// Lemmy is the part of lemmyclient.Client the scheduler uses.
type Lemmy interface {
	CommunityID(ctx context.Context, name string) (int64, error)
	UploadImage(ctx context.Context, contentType string, data []byte) (string, error)
	CreatePost(ctx context.Context, post lemmyclient.NewPost) (lemmyclient.PostResult, error)
}

// Heartbeat records when the loop last ticked. It is deliberately in memory
// only: after a restart it reads "never" until the loop actually runs again.
type Heartbeat struct{ last atomic.Pointer[time.Time] }

func (h *Heartbeat) beat(t time.Time) { h.last.Store(&t) }

// Last returns the time of the latest tick, and false before the first one.
func (h *Heartbeat) Last() (time.Time, bool) {
	if t := h.last.Load(); t != nil {
		return *t, true
	}
	return time.Time{}, false
}

// Scheduler is the poll loop.
type Scheduler struct {
	store     Store
	accounts  Accounts
	lemmy     Lemmy
	config    Config
	heartbeat *Heartbeat
	now       func() time.Time
	logger    *log.Logger
}

func New(store Store, accounts Accounts, lemmy Lemmy, config Config, heartbeat *Heartbeat) *Scheduler {
	return &Scheduler{store: store, accounts: accounts, lemmy: lemmy, config: config, heartbeat: heartbeat, now: time.Now, logger: log.Default()}
}

// Run ticks until stop is cancelled. Cancelling stop lets an attempt that is
// already in flight finish and be recorded. Cancelling abort (ownership was
// lost) cancels that attempt's requests at once and leaves it unrecorded: a
// cancelled request may still have succeeded remotely, so the next owner's
// startup recovery marks the post for review.
func (s *Scheduler) Run(stop, abort context.Context) {
	ticker := time.NewTicker(TickInterval)
	defer ticker.Stop()
	for {
		if stop.Err() != nil || abort.Err() != nil {
			return
		}
		s.Tick(abort)
		select {
		case <-stop.Done():
			return
		case <-abort.Done():
			return
		case <-ticker.C:
		}
	}
}

// Tick checks every gate and, when all pass, publishes at most one post.
func (s *Scheduler) Tick(ctx context.Context) {
	defer func() { s.heartbeat.beat(s.now().UTC()) }()
	now := s.now().UTC()

	overdue, err := s.store.OverdueScheduled(ctx, now)
	if err != nil {
		s.logger.Printf("scheduler: read overdue posts: %v", err)
		return
	}
	if overdue.Count == 0 {
		if s.config.DryRun {
			s.logger.Print("scheduler (dry run): no overdue posts")
		}
		return
	}

	if reason := s.accountGate(ctx, now); reason != "" {
		s.skip(overdue, reason)
		return
	}

	// A post is "missed" once the window has closed since it fell due. Shift the
	// whole queue instead of letting the backlog post, and look again next tick.
	if s.config.Window.ClosedSince(overdue.OldestAt, now) {
		s.shift(ctx, overdue, now)
		return
	}
	if !s.config.Window.Contains(now) {
		s.skip(overdue, "outside the posting window")
		return
	}
	last, ok, err := s.store.LastAttemptFinishedAt(ctx)
	if err != nil {
		s.logger.Printf("scheduler: read last attempt: %v", err)
		return
	}
	if ok && now.Sub(last) < MinGap {
		s.skip(overdue, "minimum gap since the last attempt has not elapsed")
		return
	}

	if s.config.DryRun {
		s.logger.Printf("scheduler (dry run): would claim post %d (%d overdue); community resolution: unknown (dry run)", overdue.OldestID, overdue.Count)
		return
	}
	claimed, ok, err := s.store.ClaimDue(ctx, now)
	if err != nil {
		s.logger.Printf("scheduler: claim: %v", err)
		return
	}
	if ok {
		s.publish(ctx, claimed)
	}
}

// accountGate returns why no post may be claimed, or "" when the account allows it.
func (s *Scheduler) accountGate(ctx context.Context, now time.Time) string {
	status, err := s.accounts.Get(ctx)
	switch {
	case errors.Is(err, lemmyaccount.ErrNotConfigured):
		return "no Lemmy account is configured"
	case err != nil:
		s.logger.Printf("scheduler: read account: %v", err)
		return "the account could not be read"
	case status.AuthFailed:
		return "Lemmy authentication has failed"
	case status.QueuePausedUntil != nil && now.Before(*status.QueuePausedUntil):
		return "the queue is paused until " + status.QueuePausedUntil.UTC().Format(time.RFC3339)
	}
	return ""
}

func (s *Scheduler) skip(overdue scheduledposts.Overdue, reason string) {
	prefix := "scheduler"
	if s.config.DryRun {
		prefix += " (dry run)"
	}
	s.logger.Printf("%s: %d overdue post(s) waiting, not claiming: %s", prefix, overdue.Count, reason)
}

func (s *Scheduler) shift(ctx context.Context, overdue scheduledposts.Overdue, now time.Time) {
	days := s.config.Window.ShiftDays(overdue.OldestAt, now)
	if s.config.DryRun {
		s.logger.Printf("scheduler (dry run): the posting window was missed; would shift the schedule from %s by %d day(s)", overdue.OldestAt.Format(time.RFC3339), days)
		return
	}
	ids, err := s.store.ShiftSchedule(ctx, overdue.OldestAt, days, s.config.Window.Zone())
	if err != nil {
		s.logger.Printf("scheduler: shift schedule: %v", err)
		return
	}
	s.logger.Printf("scheduler: WARNING: the posting window was missed; shifted %d post(s) by %d day(s), ids=%v", len(ids), days, ids)
}

// publish sends the claimed post. It uses only the claimed, frozen content,
// never a fresh read, so edits made after the claim cannot change what is sent.
func (s *Scheduler) publish(ctx context.Context, claimed scheduledposts.ClaimedPost) {
	post := claimed.Post
	var result lemmyclient.PostResult
	var message string
	var rateLimited *lemmyclient.RateLimitedError

	communityID, err := s.lemmy.CommunityID(ctx, post.Community)
	if err != nil {
		message = "could not look up the community: " + describe(err)
		errors.As(err, &rateLimited)
	} else if communityID <= 0 {
		message = "could not look up the community: the instance returned an invalid id"
	} else {
		imageURLs, uploadErr := s.uploadImages(ctx, post)
		if uploadErr != nil {
			message = "could not upload image: " + describe(uploadErr)
			errors.As(uploadErr, &rateLimited)
		} else {
			body, bodyErr := replaceBodyImageTokens(post.Body, imageURLs)
			if bodyErr != nil {
				message = "could not prepare image post: " + describe(bodyErr)
			} else {
				imageURL := post.URL
				if post.TitleImage != nil {
					imageURL = imageURLs[post.TitleImage.ID]
				}
				result, err = s.lemmy.CreatePost(ctx, lemmyclient.NewPost{
					Title: post.Title, CommunityID: communityID, URL: imageURL, Body: body, NSFW: post.NSFW,
				})
				if err != nil {
					message = "Lemmy may or may not have created the post: " + describe(err)
					errors.As(err, &rateLimited)
				}
			}
		}
	}

	if ctx.Err() != nil {
		s.logger.Printf("scheduler: stopped while publishing post %d (attempt %d); startup recovery will mark it for review", post.ID, claimed.AttemptID)
		return
	}
	final := scheduledposts.FinalizeAttempt{
		PostID: post.ID, AttemptID: claimed.AttemptID, FinishedAt: s.now().UTC(),
		Outcome: scheduledposts.AttemptPosted, LemmyPostID: result.ID, LemmyPostURL: result.URL,
	}
	if message != "" {
		final.Outcome, final.Message, final.LemmyPostID, final.LemmyPostURL = scheduledposts.AttemptNeedsReview, message, 0, ""
	}
	if err := s.store.FinalizeAttempt(ctx, final); err != nil {
		s.logger.Printf("scheduler: finalize attempt %d for post %d: %v", claimed.AttemptID, post.ID, err)
		return
	}
	if final.Outcome == scheduledposts.AttemptPosted {
		s.logger.Printf("scheduler: posted %d as Lemmy post %d", post.ID, result.ID)
		return
	}
	s.logger.Printf("scheduler: post %d needs review: %s", post.ID, message)
	if rateLimited != nil && rateLimited.RetryAfter > 0 {
		// Only ever extends the one-hour pause FinalizeAttempt applied.
		if err := s.accounts.SetQueuePausedUntil(ctx, final.FinishedAt.Add(rateLimited.RetryAfter)); err != nil {
			s.logger.Printf("scheduler: extend queue pause: %v", err)
		}
	}
}

func (s *Scheduler) uploadImages(ctx context.Context, post scheduledposts.ScheduledPost) (map[int64]string, error) {
	ids := make([]int64, 0, len(post.Images))
	seen := make(map[int64]struct{}, len(post.Images))
	addID := func(id int64) {
		if _, ok := seen[id]; !ok {
			seen[id] = struct{}{}
			ids = append(ids, id)
		}
	}
	if post.TitleImage != nil {
		addID(post.TitleImage.ID)
	}
	for _, id := range scheduledposts.BodyImageIDs(post.Body) {
		addID(id)
	}
	if len(ids) == 0 {
		return map[int64]string{}, nil
	}

	metadata := make(map[int64]scheduledposts.ImageMetadata, len(post.Images))
	for _, image := range post.Images {
		metadata[image.ID] = image
	}
	for _, id := range ids {
		if _, ok := metadata[id]; !ok {
			return nil, scheduledposts.ErrImageNotFound
		}
	}

	urls := make(map[int64]string, len(ids))
	for _, id := range ids {
		image, err := s.store.GetClaimedImage(ctx, post.ID, id)
		if err != nil {
			return nil, err
		}
		imageURL, err := s.lemmy.UploadImage(ctx, image.ContentType, image.Data)
		if err != nil {
			return nil, err
		}
		if imageURL == "" {
			return nil, lemmyclient.ErrInvalidResponse
		}
		urls[id] = imageURL
	}
	return urls, nil
}

func replaceBodyImageTokens(body string, imageURLs map[int64]string) (string, error) {
	for _, id := range scheduledposts.BodyImageIDs(body) {
		imageURL, ok := imageURLs[id]
		if !ok || imageURL == "" {
			return "", scheduledposts.ErrImageNotFound
		}
		token := "[[image:" + strconv.FormatInt(id, 10) + "]]"
		body = strings.ReplaceAll(body, token, "![]("+imageURL+")")
	}
	return body, nil
}

// describe returns fixed text for an error. Raw error strings are never stored
// or logged because they could carry text from an untrusted server.
func describe(err error) string {
	var rateLimited *lemmyclient.RateLimitedError
	var apiErr *lemmyclient.APIError
	switch {
	case errors.As(err, &rateLimited):
		return "the instance is rate limiting requests"
	case errors.Is(err, lemmyclient.ErrCommunityNotFound):
		return "community not found"
	case errors.Is(err, lemmyclient.ErrUnreachable):
		return "the instance was unreachable or timed out"
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return "the request was cancelled or timed out"
	case errors.Is(err, lemmyclient.ErrInvalidResponse):
		return "the instance returned an unexpected response"
	case errors.Is(err, lemmyclient.ErrImageTooLarge):
		return "the image exceeds the Lemmy instance's upload limit"
	case errors.Is(err, lemmyclient.ErrImageUploadRejected):
		return "the instance rejected the image; it may exceed the upload limit or image uploads may be disabled"
	case errors.Is(err, scheduledposts.ErrImageNotFound):
		return "a stored image could not be found"
	case errors.Is(err, lemmyaccount.ErrNotConfigured):
		return "no Lemmy account is configured"
	case errors.Is(err, lemmyclient.ErrBadCredentials), errors.Is(err, lemmyclient.ErrTwoFactorUnsupported),
		errors.Is(err, lemmyclient.ErrAccountUnusable), errors.Is(err, lemmyclient.ErrUnsupportedVersion):
		return "could not log in to Lemmy"
	case errors.As(err, &apiErr):
		return apiErr.Error()
	}
	return "an unexpected error occurred"
}
