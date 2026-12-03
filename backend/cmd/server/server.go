package main

import (
	"fmt"
	"net/http"
	"time"

	"github.com/gumert/LemmyScheduler/backend/api"
	"github.com/gumert/LemmyScheduler/backend/gen/lemmyscheduler/v1/lemmyschedulerv1connect"
	"github.com/gumert/LemmyScheduler/backend/lemmyaccount"
	"github.com/gumert/LemmyScheduler/backend/lemmyclient"
	"github.com/gumert/LemmyScheduler/backend/scheduledposts"
)

// newServer builds the HTTP server with explicit timeouts so slow or stalled
// clients cannot hold connections open indefinitely.
func newServer(addr string, getenv func(string) string, scheduledPostStore scheduledposts.Store, imageStore scheduledposts.ImageStore, accountStore lemmyaccount.Store, heartbeat api.Heartbeat) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           newMux(getenv, scheduledPostStore, imageStore, accountStore, heartbeat),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
}

// newMux registers every route the backend serves. Keeping this separate from
// main lets tests exercise routing and method matching.
func newMux(getenv func(string) string, scheduledPostStore scheduledposts.Store, imageStore scheduledposts.ImageStore, accountStore lemmyaccount.Store, heartbeat api.Heartbeat) *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", healthHandler)

	withCORS := func(h http.Handler) http.Handler {
		return api.CORS(api.CORSAllowedOrigin(getenv), h)
	}

	path, handler := lemmyschedulerv1connect.NewScheduledPostServiceHandler(api.NewScheduledPostServer(scheduledPostStore))
	mux.Handle(path, withCORS(handler))
	path, handler = lemmyschedulerv1connect.NewLemmyAccountServiceHandler(api.NewLemmyAccountServer(accountStore, lemmyclient.New(accountStore, nil), heartbeat))
	mux.Handle(path, withCORS(handler))
	mux.Handle("/scheduled-posts/", withCORS(api.NewImageServer(imageStore).Handler()))
	return mux
}

func healthHandler(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	fmt.Fprint(w, `{"status":"ok"}`)
}
