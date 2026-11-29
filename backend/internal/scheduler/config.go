package scheduler

import (
	"fmt"
	"strconv"
)

// Config is the scheduler's environment-derived settings.
type Config struct {
	Window Window
	// DryRun evaluates and logs every gate but changes nothing and never calls Lemmy.
	DryRun bool
}

// ConfigFromEnv reads POSTING_WINDOW_START, POSTING_WINDOW_END,
// POSTING_WINDOW_TZ and SCHEDULER_DRY_RUN. The defaults leave posting
// unrestricted. Invalid values are an error so a typo cannot silently widen
// the window.
func ConfigFromEnv(getenv func(string) string) (Config, error) {
	window, err := NewWindow(
		envOr(getenv, "POSTING_WINDOW_START", "00:00"),
		envOr(getenv, "POSTING_WINDOW_END", "24:00"),
		envOr(getenv, "POSTING_WINDOW_TZ", "UTC"),
	)
	if err != nil {
		return Config{}, err
	}
	config := Config{Window: window}
	if value := getenv("SCHEDULER_DRY_RUN"); value != "" {
		if config.DryRun, err = strconv.ParseBool(value); err != nil {
			return Config{}, fmt.Errorf("SCHEDULER_DRY_RUN %q must be true or false", value)
		}
	}
	return config, nil
}

func envOr(getenv func(string) string, key, fallback string) string {
	if value := getenv(key); value != "" {
		return value
	}
	return fallback
}
