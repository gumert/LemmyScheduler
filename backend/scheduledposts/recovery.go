package scheduledposts

import (
	"net/url"
	"strings"
	"time"
)

// CanRecover reports whether a human may resolve the post with a recovery
// action. failed is treated like needs_review: both mean "a human should look".
func CanRecover(status Status) bool {
	return status == StatusNeedsReview || status == StatusFailed
}

// ValidateMarkPosted checks the optional Lemmy post address and returns it
// trimmed.
func ValidateMarkPosted(lemmyPostURL string) (string, error) {
	lemmyPostURL = strings.TrimSpace(lemmyPostURL)
	if lemmyPostURL == "" {
		return "", nil
	}
	u, err := url.Parse(lemmyPostURL)
	if err != nil || (!strings.EqualFold(u.Scheme, "http") && !strings.EqualFold(u.Scheme, "https")) ||
		u.Hostname() == "" || u.Opaque != "" || u.User != nil || u.Fragment != "" {
		return "", invalid("lemmy_post_url", "must be an absolute http or https URL")
	}
	return lemmyPostURL, nil
}

func ValidateReschedule(scheduledAt *time.Time, now time.Time) error {
	if !isFuture(scheduledAt, now) {
		return invalid("scheduled_at", "must be in the future")
	}
	return nil
}
