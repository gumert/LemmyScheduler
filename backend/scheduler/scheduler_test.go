package scheduler

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gumert/LemmyScheduler/backend/lemmyaccount"
	"github.com/gumert/LemmyScheduler/backend/lemmyclient"
	"github.com/gumert/LemmyScheduler/backend/scheduledposts"
)

const secretPassword = "s3cret-password"

var testNow = time.Date(2026, 6, 10, 12, 0, 0, 0, time.UTC)

type shiftCall struct {
	from time.Time
	days int
	zone string
}

// fakeStore holds at most one scheduled post: the live row users may edit.
type fakeStore struct {
	mu           sync.Mutex
	live         *scheduledposts.ScheduledPost
	lastFinished *time.Time
	imageData    map[int64]scheduledposts.Image
	// afterOverdue runs once OverdueScheduled has answered, before any claim.
	afterOverdue func(*fakeStore)

	writes int // claims, finalizations and shifts
	claims int
	finals []scheduledposts.FinalizeAttempt
	shifts []shiftCall
}

func duePost(at time.Time) *scheduledposts.ScheduledPost {
	return &scheduledposts.ScheduledPost{
		ID: 7, Title: "Hello", Body: "body", URL: "https://example.com", Community: "rust@lemmy.test",
		NSFW: true, Status: scheduledposts.StatusScheduled, ScheduledAt: &at,
	}
}

func (s *fakeStore) OverdueScheduled(_ context.Context, now time.Time) (scheduledposts.Overdue, error) {
	s.mu.Lock()
	var overdue scheduledposts.Overdue
	if p := s.live; p != nil && p.Status == scheduledposts.StatusScheduled && !p.ScheduledAt.After(now) {
		overdue = scheduledposts.Overdue{Count: 1, OldestID: p.ID, OldestAt: *p.ScheduledAt}
	}
	hook := s.afterOverdue
	s.mu.Unlock()
	if hook != nil {
		hook(s)
	}
	return overdue, nil
}

func (s *fakeStore) LastAttemptFinishedAt(context.Context) (time.Time, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lastFinished == nil {
		return time.Time{}, false, nil
	}
	return *s.lastFinished, true, nil
}

func (s *fakeStore) ShiftSchedule(_ context.Context, from time.Time, days int, zone string) ([]int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.writes++
	s.shifts = append(s.shifts, shiftCall{from, days, zone})
	return []int64{7}, nil
}

func (s *fakeStore) ClaimDue(_ context.Context, now time.Time) (scheduledposts.ClaimedPost, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.live == nil || s.live.Status != scheduledposts.StatusScheduled || s.live.ScheduledAt.After(now) {
		return scheduledposts.ClaimedPost{}, false, nil
	}
	s.writes++
	s.claims++
	s.live.Status = scheduledposts.StatusPosting
	claimed := *s.live
	return scheduledposts.ClaimedPost{Post: claimed, AttemptID: 1}, true, nil
}

func (s *fakeStore) GetClaimedImage(_ context.Context, postID, imageID int64) (scheduledposts.Image, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.live == nil || s.live.ID != postID || s.live.Status != scheduledposts.StatusPosting {
		return scheduledposts.Image{}, scheduledposts.ErrImageNotFound
	}
	image, ok := s.imageData[imageID]
	if !ok {
		return scheduledposts.Image{}, scheduledposts.ErrImageNotFound
	}
	image.Data = append([]byte(nil), image.Data...)
	return image, nil
}

func (s *fakeStore) FinalizeAttempt(_ context.Context, f scheduledposts.FinalizeAttempt) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.writes++
	s.finals = append(s.finals, f)
	s.live.Status = scheduledposts.StatusNeedsReview
	if f.Outcome == scheduledposts.AttemptPosted {
		s.live.Status = scheduledposts.StatusPosted
	}
	return nil
}

type fakeAccounts struct {
	status lemmyaccount.Status
	err    error
	paused []time.Time
}

func (a *fakeAccounts) Get(context.Context) (lemmyaccount.Status, error) { return a.status, a.err }
func (a *fakeAccounts) SetQueuePausedUntil(_ context.Context, until time.Time) error {
	a.paused = append(a.paused, until)
	return nil
}

type fakeLemmy struct {
	communityID  int64
	communityErr error
	createErr    error
	uploadErr    error
	result       lemmyclient.PostResult
	onCreate     func()

	resolves   int
	uploads    []scheduledposts.Image
	uploadURLs []string
	creates    []lemmyclient.NewPost
}

func (l *fakeLemmy) CommunityID(context.Context, string) (int64, error) {
	l.resolves++
	return l.communityID, l.communityErr
}

func (l *fakeLemmy) UploadImage(_ context.Context, contentType string, data []byte) (string, error) {
	l.uploads = append(l.uploads, scheduledposts.Image{
		ImageMetadata: scheduledposts.ImageMetadata{ContentType: contentType},
		Data:          append([]byte(nil), data...),
	})
	if l.uploadErr != nil {
		return "", l.uploadErr
	}
	if len(l.uploadURLs) < len(l.uploads) {
		return "", lemmyclient.ErrInvalidResponse
	}
	return l.uploadURLs[len(l.uploads)-1], nil
}

func (l *fakeLemmy) CreatePost(_ context.Context, post lemmyclient.NewPost) (lemmyclient.PostResult, error) {
	l.creates = append(l.creates, post)
	if l.onCreate != nil {
		l.onCreate()
	}
	return l.result, l.createErr
}

type harness struct {
	*Scheduler
	store    *fakeStore
	accounts *fakeAccounts
	lemmy    *fakeLemmy
	logs     *bytes.Buffer
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	window, err := NewWindow("00:00", "24:00", "UTC")
	if err != nil {
		t.Fatal(err)
	}
	h := &harness{
		store: &fakeStore{live: duePost(testNow.Add(-time.Minute))},
		accounts: &fakeAccounts{status: lemmyaccount.Status{
			Account: lemmyaccount.Account{InstanceURL: "https://lemmy.test", Username: "me", Password: secretPassword},
		}},
		lemmy: &fakeLemmy{communityID: 3, result: lemmyclient.PostResult{ID: 99, URL: "https://lemmy.test/post/99"}},
		logs:  &bytes.Buffer{},
	}
	h.Scheduler = New(h.store, h.accounts, h.lemmy, Config{Window: window}, &Heartbeat{})
	h.now = func() time.Time { return testNow }
	h.logger.SetOutput(h.logs)
	return h
}

func (h *harness) setWindow(t *testing.T, start, end, zone string) {
	t.Helper()
	w, err := NewWindow(start, end, zone)
	if err != nil {
		t.Fatal(err)
	}
	h.config.Window = w
}

func (h *harness) setNow(t time.Time) { h.now = func() time.Time { return t } }

func TestTickPublishesDuePost(t *testing.T) {
	h := newHarness(t)
	h.Tick(context.Background())
	if len(h.lemmy.creates) != 1 || h.lemmy.creates[0] != (lemmyclient.NewPost{Title: "Hello", CommunityID: 3, URL: "https://example.com", Body: "body", NSFW: true}) {
		t.Fatalf("creates = %+v", h.lemmy.creates)
	}
	if len(h.store.finals) != 1 || h.store.finals[0].Outcome != scheduledposts.AttemptPosted ||
		h.store.finals[0].LemmyPostID != 99 || h.store.finals[0].LemmyPostURL != "https://lemmy.test/post/99" {
		t.Fatalf("finals = %+v", h.store.finals)
	}
	if _, ok := h.heartbeat.Last(); !ok {
		t.Fatal("heartbeat not recorded")
	}
}

func TestTickPublishesTitleAndBodyImages(t *testing.T) {
	h := newHarness(t)
	title := scheduledposts.ImageMetadata{ID: 1, ContentType: "image/png"}
	body := scheduledposts.ImageMetadata{ID: 2, ContentType: "image/jpeg"}
	h.store.live.URL = ""
	h.store.live.TitleImage = &title
	h.store.live.Images = []scheduledposts.ImageMetadata{title, body}
	h.store.live.Body = "before [[image:1]] plus [[image:2]] and [[image:2]] after"
	h.store.imageData = map[int64]scheduledposts.Image{
		1: {ImageMetadata: title, Data: []byte("title-bytes")},
		2: {ImageMetadata: body, Data: []byte("body-bytes")},
	}
	h.lemmy.uploadURLs = []string{
		"https://lemmy.test/api/v4/image/title.png",
		"https://lemmy.test/api/v4/image/body.jpg",
	}

	h.Tick(context.Background())

	if len(h.lemmy.uploads) != 2 || string(h.lemmy.uploads[0].Data) != "title-bytes" ||
		string(h.lemmy.uploads[1].Data) != "body-bytes" {
		t.Fatalf("uploads = %+v", h.lemmy.uploads)
	}
	want := lemmyclient.NewPost{
		Title: "Hello", CommunityID: 3, URL: h.lemmy.uploadURLs[0],
		Body: "before ![](" + h.lemmy.uploadURLs[0] + ") plus ![](" + h.lemmy.uploadURLs[1] +
			") and ![](" + h.lemmy.uploadURLs[1] + ") after",
		NSFW: true,
	}
	if len(h.lemmy.creates) != 1 || h.lemmy.creates[0] != want {
		t.Fatalf("creates = %+v, want %+v", h.lemmy.creates, want)
	}
	if len(h.store.finals) != 1 || h.store.finals[0].Outcome != scheduledposts.AttemptPosted {
		t.Fatalf("finals = %+v", h.store.finals)
	}
}

// SAFETY TEST: every failure ends as needs_review after at most one create-post request, and a
// needs_review post is never published again.
func TestFailuresNeedReviewWithAtMostOneCreate(t *testing.T) {
	cases := map[string]struct {
		prep        func(*harness)
		wantCreates int
	}{
		"community not found":   {func(h *harness) { h.lemmy.communityErr = lemmyclient.ErrCommunityNotFound }, 0},
		"community rate limit":  {func(h *harness) { h.lemmy.communityErr = &lemmyclient.RateLimitedError{RetryAfter: time.Minute} }, 0},
		"community unreachable": {func(h *harness) { h.lemmy.communityErr = lemmyclient.ErrUnreachable }, 0},
		"community invalid id":  {func(h *harness) { h.lemmy.communityID = 0 }, 0},
		"title image":           {func(h *harness) { h.store.live.TitleImage = &scheduledposts.ImageMetadata{ID: 1} }, 0},
		"body image": {func(h *harness) {
			h.store.live.Images = []scheduledposts.ImageMetadata{{ID: 1}}
			h.store.live.Body = "image [[image:1]]"
		}, 0},
		"unauthorized":    {func(h *harness) { h.lemmy.createErr = &lemmyclient.APIError{Status: 401} }, 1},
		"bad request":     {func(h *harness) { h.lemmy.createErr = &lemmyclient.APIError{Status: 400, Code: "locked"} }, 1},
		"rate limited":    {func(h *harness) { h.lemmy.createErr = &lemmyclient.RateLimitedError{} }, 1},
		"server error":    {func(h *harness) { h.lemmy.createErr = lemmyclient.ErrUnreachable }, 1},
		"timeout":         {func(h *harness) { h.lemmy.createErr = context.DeadlineExceeded }, 1},
		"cancelled":       {func(h *harness) { h.lemmy.createErr = context.Canceled }, 1},
		"unreadable body": {func(h *harness) { h.lemmy.createErr = lemmyclient.ErrInvalidResponse }, 1},
		"unknown error":   {func(h *harness) { h.lemmy.createErr = errors.New("boom") }, 1},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			tc.prep(h)
			h.Tick(context.Background())
			if len(h.store.finals) != 1 || h.store.finals[0].Outcome != scheduledposts.AttemptNeedsReview || h.store.finals[0].Message == "" {
				t.Fatalf("finals = %+v", h.store.finals)
			}
			if len(h.lemmy.creates) != tc.wantCreates {
				t.Fatalf("creates = %d, want %d", len(h.lemmy.creates), tc.wantCreates)
			}
			// Once the queue pause has expired the post itself must stay put.
			h.setNow(testNow.Add(24 * time.Hour))
			h.Tick(context.Background())
			if len(h.lemmy.creates) != tc.wantCreates || h.store.claims != 1 {
				t.Fatalf("needs_review post was retried: creates=%d claims=%d", len(h.lemmy.creates), h.store.claims)
			}
		})
	}
}

// SAFETY TEST: an image-upload failure stops before post creation and the claimed post is not automatically retried.
func TestImageUploadFailureNeedsReviewWithoutCreate(t *testing.T) {
	h := newHarness(t)
	image := scheduledposts.ImageMetadata{ID: 1, ContentType: "image/png"}
	h.store.live.TitleImage = &image
	h.store.live.URL = ""
	h.store.live.Images = []scheduledposts.ImageMetadata{image}
	h.store.imageData = map[int64]scheduledposts.Image{
		1: {ImageMetadata: image, Data: []byte("image-bytes")},
	}
	h.lemmy.uploadErr = lemmyclient.ErrImageTooLarge

	h.Tick(context.Background())
	h.setNow(testNow.Add(24 * time.Hour))
	h.Tick(context.Background())

	if len(h.lemmy.uploads) != 1 || len(h.lemmy.creates) != 0 || h.store.claims != 1 {
		t.Fatalf("uploads=%d creates=%d claims=%d", len(h.lemmy.uploads), len(h.lemmy.creates), h.store.claims)
	}
	if len(h.store.finals) != 1 || h.store.finals[0].Outcome != scheduledposts.AttemptNeedsReview ||
		!strings.Contains(h.store.finals[0].Message, "upload limit") {
		t.Fatalf("finals = %+v", h.store.finals)
	}
}

// SAFETY TEST: only the content frozen at claim time is published, even if the post changes
// between the preliminary check and the claim.
func TestPublishesOnlyFrozenClaimedContent(t *testing.T) {
	h := newHarness(t)
	h.store.afterOverdue = func(s *fakeStore) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.live.Title = "Changed"
	}
	h.Tick(context.Background())
	if len(h.lemmy.creates) != 1 || h.lemmy.creates[0].Title != "Changed" {
		t.Fatalf("creates = %+v, want the content as of the claim", h.lemmy.creates)
	}

	// An image attached before the claim stops the post: it is judged on the claimed row.
	h = newHarness(t)
	h.store.afterOverdue = func(s *fakeStore) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.live.Images = []scheduledposts.ImageMetadata{{ID: 1}}
		s.live.Body = "image [[image:1]]"
	}
	h.Tick(context.Background())
	if len(h.lemmy.creates) != 0 || h.store.finals[0].Outcome != scheduledposts.AttemptNeedsReview {
		t.Fatalf("creates=%d finals=%+v", len(h.lemmy.creates), h.store.finals)
	}
}

// SAFETY TEST: account state, an active pause, the posting window and the minimum gap are all
// checked before claiming.
func TestGatesSkipClaiming(t *testing.T) {
	later := testNow.Add(time.Hour)
	cases := map[string]func(*harness, *testing.T){
		"no account":   func(h *harness, _ *testing.T) { h.accounts.err = lemmyaccount.ErrNotConfigured },
		"auth failed":  func(h *harness, _ *testing.T) { h.accounts.status.AuthFailed = true },
		"queue paused": func(h *harness, _ *testing.T) { h.accounts.status.QueuePausedUntil = &later },
		"outside window": func(h *harness, t *testing.T) {
			h.setWindow(t, "13:00", "14:00", "UTC") // it is 12:00 and the post is not old enough to be missed
		},
		"within gap": func(h *harness, _ *testing.T) {
			recent := testNow.Add(-MinGap + time.Second)
			h.store.lastFinished = &recent
		},
	}
	for name, prep := range cases {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			prep(h, t)
			h.Tick(context.Background())
			if h.store.writes != 0 || len(h.lemmy.creates) != 0 || h.lemmy.resolves != 0 {
				t.Fatalf("skipped tick wrote or called Lemmy: writes=%d resolves=%d", h.store.writes, h.lemmy.resolves)
			}
			if _, ok := h.heartbeat.Last(); !ok {
				t.Fatal("skipped ticks must still beat")
			}
		})
	}

	t.Run("expired pause and elapsed gap allow posting", func(t *testing.T) {
		h := newHarness(t)
		earlier := testNow.Add(-time.Hour)
		h.accounts.status.QueuePausedUntil = &earlier
		old := testNow.Add(-MinGap)
		h.store.lastFinished = &old
		h.Tick(context.Background())
		if h.store.claims != 1 {
			t.Fatal("expected a claim once the pause and gap have passed")
		}
	})
}

// SAFETY TEST: overdue posts are never burst-posted; after downtime spanning several missed
// windows the schedule shifts once, by the smallest whole number of days.
func TestMissedWindowShiftsOnce(t *testing.T) {
	h := newHarness(t)
	h.setWindow(t, "09:00", "10:00", "UTC")
	h.setNow(time.Date(2026, 6, 10, 9, 30, 0, 0, time.UTC))
	due := time.Date(2026, 6, 6, 9, 15, 0, 0, time.UTC) // four windows ago
	h.store.live = duePost(due)

	h.Tick(context.Background())
	if h.store.claims != 0 || len(h.lemmy.creates) != 0 {
		t.Fatal("a post from a missed window must not be claimed")
	}
	// 06-06 09:15 plus 4 days is 06-10 09:15, already past; plus 5 days is in the future.
	if len(h.store.shifts) != 1 || h.store.shifts[0] != (shiftCall{due, 5, "UTC"}) {
		t.Fatalf("shifts = %+v", h.store.shifts)
	}
	if !strings.Contains(h.logs.String(), "WARNING") {
		t.Fatal("the shift must be logged loudly")
	}
}

// SAFETY TEST: dry run evaluates the gates but makes no database writes and no Lemmy calls.
func TestDryRunWritesNothingAndCallsNoLemmy(t *testing.T) {
	h := newHarness(t)
	h.config.DryRun = true
	h.Tick(context.Background())
	if h.store.writes != 0 || h.lemmy.resolves != 0 || len(h.lemmy.creates) != 0 {
		t.Fatalf("dry run wrote or called Lemmy: writes=%d resolves=%d", h.store.writes, h.lemmy.resolves)
	}
	if !strings.Contains(h.logs.String(), "would claim post 7") || !strings.Contains(h.logs.String(), "unknown (dry run)") {
		t.Fatalf("log = %q", h.logs)
	}

	h.setWindow(t, "09:00", "10:00", "UTC")
	h.setNow(time.Date(2026, 6, 10, 9, 30, 0, 0, time.UTC))
	h.store.live = duePost(time.Date(2026, 6, 6, 9, 15, 0, 0, time.UTC))
	h.Tick(context.Background())
	if h.store.writes != 0 || !strings.Contains(h.logs.String(), "would shift") {
		t.Fatalf("dry run shift: writes=%d log=%q", h.store.writes, h.logs)
	}
}

// SAFETY TEST: a 429 extends the queue pause to Retry-After, and no other failure touches it.
func TestRateLimitExtendsPause(t *testing.T) {
	h := newHarness(t)
	h.lemmy.createErr = &lemmyclient.RateLimitedError{RetryAfter: 3 * time.Hour}
	h.Tick(context.Background())
	if len(h.accounts.paused) != 1 || !h.accounts.paused[0].Equal(testNow.Add(3*time.Hour)) {
		t.Fatalf("paused = %v", h.accounts.paused)
	}

	h = newHarness(t)
	h.lemmy.createErr = lemmyclient.ErrUnreachable
	h.Tick(context.Background())
	if len(h.accounts.paused) != 0 {
		t.Fatalf("only a 429 may extend the pause, got %v", h.accounts.paused)
	}

	h = newHarness(t)
	image := scheduledposts.ImageMetadata{ID: 1, ContentType: "image/png"}
	h.store.live.TitleImage = &image
	h.store.live.URL = ""
	h.store.live.Images = []scheduledposts.ImageMetadata{image}
	h.store.imageData = map[int64]scheduledposts.Image{
		1: {ImageMetadata: image, Data: []byte("image-bytes")},
	}
	h.lemmy.uploadErr = &lemmyclient.RateLimitedError{RetryAfter: 3 * time.Hour}
	h.Tick(context.Background())
	if len(h.accounts.paused) != 1 || !h.accounts.paused[0].Equal(testNow.Add(3*time.Hour)) ||
		len(h.lemmy.creates) != 0 {
		t.Fatalf("upload rate limit: paused=%v creates=%d", h.accounts.paused, len(h.lemmy.creates))
	}
}

// SAFETY TEST: a normal stop lets the in-flight attempt finish and be recorded.
func TestStopDrainsInFlightAttempt(t *testing.T) {
	h := newHarness(t)
	stop, stopNow := context.WithCancel(context.Background())
	h.lemmy.onCreate = stopNow
	done := make(chan struct{})
	go func() {
		defer close(done)
		h.Run(stop, context.Background())
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return after stop")
	}
	if len(h.store.finals) != 1 || h.store.finals[0].Outcome != scheduledposts.AttemptPosted {
		t.Fatalf("finals = %+v", h.store.finals)
	}
}

// SAFETY TEST: losing ownership cancels the in-flight attempt and records nothing, so the next
// owner's recovery reviews it instead of the scheduler guessing.
func TestAbortLeavesAttemptUnrecorded(t *testing.T) {
	h := newHarness(t)
	abort, abortNow := context.WithCancel(context.Background())
	h.lemmy.onCreate = abortNow
	h.lemmy.createErr = context.Canceled
	h.Run(context.Background(), abort)
	if len(h.store.finals) != 0 || len(h.accounts.paused) != 0 || len(h.lemmy.creates) != 1 {
		t.Fatalf("finals=%+v creates=%d", h.store.finals, len(h.lemmy.creates))
	}
}

// SAFETY TEST: no attempt message or log line contains the password, even when an error does.
func TestSecretsStayOutOfMessagesAndLogs(t *testing.T) {
	h := newHarness(t)
	h.lemmy.createErr = errors.New("echo " + secretPassword)
	h.Tick(context.Background())
	h.lemmy.createErr = nil
	h.lemmy.communityErr = errors.New("echo " + secretPassword)
	h.store.live = duePost(testNow.Add(-time.Minute))
	h.setNow(testNow.Add(time.Hour))
	h.Tick(context.Background())
	if len(h.store.finals) != 2 {
		t.Fatalf("finals = %d", len(h.store.finals))
	}
	for _, f := range h.store.finals {
		if strings.Contains(f.Message, secretPassword) {
			t.Fatalf("message %q leaks the password", f.Message)
		}
	}
	if strings.Contains(h.logs.String(), secretPassword) {
		t.Fatalf("log leaks the password: %s", h.logs)
	}
}
