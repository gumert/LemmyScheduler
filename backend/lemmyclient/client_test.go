package lemmyclient

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gumert/LemmyScheduler/backend/lemmyaccount"
)

type fakeStore struct {
	mu      sync.Mutex
	status  *lemmyaccount.Status
	results []lemmyaccount.LoginResult
}

func (s *fakeStore) Get(context.Context) (lemmyaccount.Status, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.status == nil {
		return lemmyaccount.Status{}, lemmyaccount.ErrNotConfigured
	}
	return *s.status, nil
}

func (s *fakeStore) Save(context.Context, lemmyaccount.Account, lemmyaccount.LoginResult) error {
	return nil
}

func (s *fakeStore) RecordLogin(_ context.Context, _ int64, r lemmyaccount.LoginResult) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.results = append(s.results, r)
	return nil
}
func (s *fakeStore) SetQueuePausedUntil(context.Context, time.Time) error { return nil }
func (s *fakeStore) ClearQueuePausedUntil(context.Context) error          { return nil }

func (s *fakeStore) lastResult(t *testing.T) lemmyaccount.LoginResult {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.results) == 0 {
		t.Fatal("no login result recorded")
	}
	return s.results[len(s.results)-1]
}

const secretPassword = "hunter2-secret"

// lemmy is a fake instance. Each handler can be replaced per test.
type lemmy struct {
	version      string
	logins       atomic.Int32
	accountCalls atomic.Int32
	loginStatus  int
	loginBody    string
	// validToken is the only token /account accepts.
	validToken atomic.Value
	redirectTo string
	rejectAll  atomic.Bool
}

func (l *lemmy) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v4/site", func(w http.ResponseWriter, r *http.Request) {
		if l.version == "" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{"version":"` + l.version + `"}`))
	})
	mux.HandleFunc("POST /api/v4/account/auth/login", func(w http.ResponseWriter, r *http.Request) {
		l.logins.Add(1)
		if l.redirectTo != "" {
			http.Redirect(w, r, l.redirectTo, http.StatusTemporaryRedirect)
			return
		}
		if l.loginStatus != 0 {
			w.WriteHeader(l.loginStatus)
			_, _ = w.Write([]byte(l.loginBody))
			return
		}
		var in struct {
			Username string `json:"username_or_email"`
			Password string `json:"password"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		if in.Password != secretPassword {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"incorrect_login"}`))
			return
		}
		token := "jwt-" + string(rune('a'+l.logins.Load()))
		l.validToken.Store(token)
		_, _ = w.Write([]byte(`{"jwt":"` + token + `","registration_created":false,"verify_email_sent":false}`))
	})
	mux.HandleFunc("GET /api/v4/account", func(w http.ResponseWriter, r *http.Request) {
		l.accountCalls.Add(1)
		valid, _ := l.validToken.Load().(string)
		if l.rejectAll.Load() || valid == "" || r.Header.Get("Authorization") != "Bearer "+valid {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"not_logged_in"}`))
			return
		}
		_, _ = w.Write([]byte(`{"follows":[{"community":{"id":7,"name":"rust","title":"Rust","ap_id":"https://other.example/c/rust"}},{"community":{"id":8,"name":"go","ap_id":"https://lemmy.test/c/go"}}]}`))
	})
	mux.HandleFunc("GET /api/v4/community", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("name") != "rust@other.example" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"couldnt_find_community"}`))
			return
		}
		_, _ = w.Write([]byte(`{"community_view":{"community":{"id":7,"name":"rust"}}}`))
	})
	return mux
}

func setup(t *testing.T) (Client, *lemmy, *fakeStore, lemmyaccount.Account) {
	t.Helper()
	l := &lemmy{version: "1.0.0"}
	srv := httptest.NewServer(l.handler())
	t.Cleanup(srv.Close)
	account := lemmyaccount.Account{InstanceURL: srv.URL, Username: "me", Password: secretPassword}
	store := &fakeStore{status: &lemmyaccount.Status{Account: account}}
	return New(store, nil), l, store, account
}

func TestValidate(t *testing.T) {
	ctx := context.Background()
	t.Run("ok", func(t *testing.T) {
		c, _, store, account := setup(t)
		if err := c.Validate(ctx, account); err != nil {
			t.Fatalf("Validate: %v", err)
		}
		if len(store.results) != 0 {
			t.Fatal("Validate must not record a login result")
		}
	})
	t.Run("wrong password", func(t *testing.T) {
		c, _, _, account := setup(t)
		account.Password = "nope"
		if err := c.Validate(ctx, account); !errors.Is(err, ErrBadCredentials) {
			t.Fatalf("got %v, want ErrBadCredentials", err)
		}
	})
	t.Run("old instance without v4", func(t *testing.T) {
		c, l, _, account := setup(t)
		l.version = ""
		if err := c.Validate(ctx, account); !errors.Is(err, ErrUnsupportedVersion) {
			t.Fatalf("got %v, want ErrUnsupportedVersion", err)
		}
		if l.logins.Load() != 0 {
			t.Fatal("credentials were sent to an unsupported instance")
		}
	})
	t.Run("version below 1.0", func(t *testing.T) {
		c, l, _, account := setup(t)
		l.version = "0.19.5"
		if err := c.Validate(ctx, account); !errors.Is(err, ErrUnsupportedVersion) {
			t.Fatalf("got %v, want ErrUnsupportedVersion", err)
		}
	})
	loginErrors := map[string]error{
		`{"error":"missing_totp_token"}`: ErrTwoFactorUnsupported,
		`{"error":"email_not_verified"}`: ErrAccountUnusable,
		`{"error":"site_ban"}`:           ErrAccountUnusable,
	}
	for body, want := range loginErrors {
		t.Run(body, func(t *testing.T) {
			c, l, _, account := setup(t)
			l.loginStatus, l.loginBody = http.StatusBadRequest, body
			if err := c.Validate(ctx, account); !errors.Is(err, want) {
				t.Fatalf("got %v, want %v", err, want)
			}
		})
	}
	t.Run("rate limited", func(t *testing.T) {
		c, l, _, account := setup(t)
		l.loginStatus = http.StatusTooManyRequests
		err := c.Validate(ctx, account)
		var rl *RateLimitedError
		if !errors.Is(err, ErrRateLimited) || !errors.As(err, &rl) {
			t.Fatalf("got %v, want rate limited", err)
		}
	})
	t.Run("unreachable", func(t *testing.T) {
		c, _, _, account := setup(t)
		account.InstanceURL = "http://127.0.0.1:1"
		if err := c.Validate(ctx, account); !errors.Is(err, ErrUnreachable) {
			t.Fatalf("got %v, want ErrUnreachable", err)
		}
	})
	t.Run("server error", func(t *testing.T) {
		c, l, _, account := setup(t)
		l.loginStatus = http.StatusBadGateway
		if err := c.Validate(ctx, account); !errors.Is(err, ErrUnreachable) {
			t.Fatalf("got %v, want ErrUnreachable", err)
		}
	})
}

func TestValidateTimesOut(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
		}
	}))
	defer srv.Close()
	c := New(&fakeStore{}, &http.Client{Timeout: 50 * time.Millisecond})
	err := c.Validate(context.Background(), lemmyaccount.Account{InstanceURL: srv.URL})
	if !errors.Is(err, ErrUnreachable) {
		t.Fatalf("got %v, want ErrUnreachable", err)
	}
}

// SAFETY TEST: login never follows a redirect, so credentials cannot reach another host.
func TestLoginDoesNotFollowRedirects(t *testing.T) {
	var hit atomic.Bool
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hit.Store(true) }))
	defer other.Close()
	c, l, _, account := setup(t)
	l.redirectTo = other.URL
	if err := c.Validate(context.Background(), account); err == nil {
		t.Fatal("expected an error")
	}
	if hit.Load() {
		t.Fatal("login followed a redirect to another host")
	}
}

func TestFollowedCommunitiesLogsInLazilyAndRecords(t *testing.T) {
	c, l, store, _ := setup(t)
	ctx := context.Background()
	got, err := c.FollowedCommunities(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0] != (Community{ID: 7, Name: "rust@other.example", Title: "Rust"}) || got[1].Name != "go@lemmy.test" {
		t.Fatalf("communities = %+v", got)
	}
	if _, err := c.FollowedCommunities(ctx); err != nil {
		t.Fatal(err)
	}
	if l.logins.Load() != 1 {
		t.Fatalf("logins = %d, want the token to be reused", l.logins.Load())
	}
	if r := store.lastResult(t); !r.OK || r.At.IsZero() {
		t.Fatalf("login result = %+v", r)
	}
}

func TestReloginOnceOnUnauthorized(t *testing.T) {
	c, l, _, _ := setup(t)
	ctx := context.Background()
	if _, err := c.FollowedCommunities(ctx); err != nil {
		t.Fatal(err)
	}
	l.validToken.Store("rotated") // the instance invalidated our token
	if _, err := c.FollowedCommunities(ctx); err != nil {
		t.Fatalf("expected a transparent re-login, got %v", err)
	}
	if l.logins.Load() != 2 || l.accountCalls.Load() != 3 {
		t.Fatalf("logins=%d accountCalls=%d, want 2 and 3", l.logins.Load(), l.accountCalls.Load())
	}
}

// SAFETY TEST: a persistent 401 triggers one re-login and one retry, never a loop.
func TestPersistent401IsNotRetriedForever(t *testing.T) {
	c, l, _, _ := setup(t)
	ctx := context.Background()
	if _, err := c.FollowedCommunities(ctx); err != nil {
		t.Fatal(err)
	}
	// Every login now yields a token the instance still rejects.
	l.rejectAll.Store(true)
	c.Reset()
	_, err := c.FollowedCommunities(ctx)
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Status != http.StatusUnauthorized {
		t.Fatalf("got %v, want a 401 APIError", err)
	}
	if l.accountCalls.Load() != 3 {
		t.Fatalf("accountCalls = %d, want exactly one retry", l.accountCalls.Load())
	}
}

// SAFETY TEST: a lazy bad-credential login is recorded as authentication failure without leaking secrets.
func TestFailedLazyLoginIsRecorded(t *testing.T) {
	c, _, store, _ := setup(t)
	store.status.Account.Password = "changed"
	if _, err := c.FollowedCommunities(context.Background()); !errors.Is(err, ErrBadCredentials) {
		t.Fatalf("got %v", err)
	}
	r := store.lastResult(t)
	if r.OK || !r.AuthFailed || r.Error == "" {
		t.Fatalf("login result = %+v", r)
	}
	if strings.Contains(r.Error, "changed") || strings.Contains(r.Error, secretPassword) {
		t.Fatalf("recorded error leaks the password: %q", r.Error)
	}
}

// SAFETY TEST: a lazy version-probe failure is recorded without marking credentials invalid.
func TestLazyVersionProbeFailureIsRecorded(t *testing.T) {
	c, l, store, _ := setup(t)
	l.version = ""
	if _, err := c.FollowedCommunities(context.Background()); !errors.Is(err, ErrUnsupportedVersion) {
		t.Fatalf("got %v, want unsupported-version error", err)
	}
	result := store.lastResult(t)
	if result.OK || result.AuthFailed || result.Error == "" {
		t.Fatalf("version probe result = %+v", result)
	}
}

// SAFETY TEST: unsupported two-factor login marks authentication as failed.
func TestLazyTwoFactorFailureMarksAuthenticationFailed(t *testing.T) {
	c, l, store, _ := setup(t)
	l.loginStatus = http.StatusBadRequest
	l.loginBody = `{"error":"missing_totp_token"}`
	if _, err := c.FollowedCommunities(context.Background()); !errors.Is(err, ErrTwoFactorUnsupported) {
		t.Fatalf("got %v, want unsupported-two-factor error", err)
	}
	result := store.lastResult(t)
	if result.OK || !result.AuthFailed {
		t.Fatalf("two-factor login result = %+v", result)
	}
}

func TestResetDropsToken(t *testing.T) {
	c, l, _, _ := setup(t)
	ctx := context.Background()
	if _, err := c.FollowedCommunities(ctx); err != nil {
		t.Fatal(err)
	}
	c.Reset()
	if _, err := c.FollowedCommunities(ctx); err != nil {
		t.Fatal(err)
	}
	if l.logins.Load() != 2 {
		t.Fatalf("logins = %d, want a fresh login after Reset", l.logins.Load())
	}
}

func TestNoAccount(t *testing.T) {
	c := New(&fakeStore{}, nil)
	if _, err := c.FollowedCommunities(context.Background()); !errors.Is(err, lemmyaccount.ErrNotConfigured) {
		t.Fatalf("got %v", err)
	}
}

func TestCommunityID(t *testing.T) {
	c, _, _, _ := setup(t)
	ctx := context.Background()
	id, err := c.CommunityID(ctx, "rust@other.example")
	if err != nil || id != 7 {
		t.Fatalf("id=%d err=%v", id, err)
	}
	if _, err := c.CommunityID(ctx, "missing"); !errors.Is(err, ErrCommunityNotFound) {
		t.Fatalf("got %v, want ErrCommunityNotFound", err)
	}
}

func TestV3AccountAndCommunities(t *testing.T) {
	var logins, siteCalls, communityCalls atomic.Int32
	var rejectToken atomic.Bool
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v3/site", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "" {
			_, _ = w.Write([]byte(`{"version":"0.19.12"}`))
			return
		}
		siteCalls.Add(1)
		if rejectToken.Swap(false) {
			// v3's optional authentication may return a site without my_user.
			_, _ = w.Write([]byte(`{"version":"0.19.12"}`))
			return
		}
		if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer jwt-") {
			t.Errorf("missing bearer token on v3 site")
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{"version":"0.19.12","my_user":{"follows":[{"community":{"id":7,"name":"rust","title":"Rust","actor_id":"https://other.example/c/rust"}}]}}`))
	})
	mux.HandleFunc("POST /api/v3/user/login", func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			Username string `json:"username_or_email"`
			Password string `json:"password"`
		}
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
			t.Errorf("decode login: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if input.Username != "me" || input.Password != secretPassword {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"incorrect_login"}`))
			return
		}
		logins.Add(1)
		_, _ = w.Write([]byte(`{"jwt":"jwt-test"}`))
	})
	mux.HandleFunc("GET /api/v3/community", func(w http.ResponseWriter, r *http.Request) {
		communityCalls.Add(1)
		if r.Header.Get("Authorization") != "Bearer jwt-test" || r.URL.Query().Get("name") != "rust@other.example" {
			t.Errorf("unexpected v3 community request")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		_, _ = w.Write([]byte(`{"community_view":{"community":{"id":7}}}`))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	account := lemmyaccount.Account{InstanceURL: srv.URL, Username: "me", Password: secretPassword}
	store := &fakeStore{status: &lemmyaccount.Status{Account: account}}
	client := New(store, nil)
	ctx := context.Background()
	if err := client.Validate(ctx, account); err != nil {
		t.Fatalf("v3 validation: %v", err)
	}
	wrong := account
	wrong.Password = "wrong"
	if err := client.Validate(ctx, wrong); !errors.Is(err, ErrBadCredentials) {
		t.Fatalf("v3 wrong password: %v", err)
	}
	got, err := client.FollowedCommunities(ctx)
	if err != nil || len(got) != 1 || got[0] != (Community{ID: 7, Name: "rust@other.example", Title: "Rust"}) {
		t.Fatalf("v3 follows: %+v, %v", got, err)
	}
	id, err := client.CommunityID(ctx, "rust@other.example")
	if err != nil || id != 7 || communityCalls.Load() != 1 {
		t.Fatalf("v3 community id: %d, %v", id, err)
	}
	rejectToken.Store(true)
	if _, err := client.FollowedCommunities(ctx); err != nil {
		t.Fatalf("v3 re-login: %v", err)
	}
	if logins.Load() != 3 || siteCalls.Load() != 3 {
		t.Fatalf("logins=%d authenticated site calls=%d", logins.Load(), siteCalls.Load())
	}
	if !store.lastResult(t).OK {
		t.Fatal("v3 re-login result was not recorded")
	}
}

func TestVersionDetectionDoesNotFallbackOnServerFailure(t *testing.T) {
	var v3Calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/v3/") {
			v3Calls.Add(1)
		}
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	err := New(&fakeStore{}, nil).Validate(context.Background(), lemmyaccount.Account{InstanceURL: srv.URL})
	if !errors.Is(err, ErrUnreachable) || v3Calls.Load() != 0 {
		t.Fatalf("error=%v, v3 calls=%d", err, v3Calls.Load())
	}
}

// SAFETY TEST: credentials are never sent to an instance whose version is unsupported.
func TestV3UnsupportedVersionDoesNotSendCredentials(t *testing.T) {
	var loginCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v3/site":
			_, _ = w.Write([]byte(`{"version":"0.18.5"}`))
		case "/api/v3/user/login":
			loginCalls.Add(1)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	err := New(&fakeStore{}, nil).Validate(context.Background(), lemmyaccount.Account{InstanceURL: srv.URL, Password: secretPassword})
	if !errors.Is(err, ErrUnsupportedVersion) || loginCalls.Load() != 0 {
		t.Fatalf("error=%v, login calls=%d", err, loginCalls.Load())
	}
}

func TestV3SiteMissingUserDoesNotReturnEmptySuggestions(t *testing.T) {
	var logins, sites atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v3/site":
			if r.Header.Get("Authorization") != "" {
				sites.Add(1)
			}
			_, _ = w.Write([]byte(`{"version":"0.19.12"}`))
		case "/api/v3/user/login":
			logins.Add(1)
			_, _ = w.Write([]byte(`{"jwt":"jwt-test"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	store := &fakeStore{status: &lemmyaccount.Status{Account: lemmyaccount.Account{InstanceURL: srv.URL}}}
	_, err := New(store, nil).FollowedCommunities(context.Background())
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Status != http.StatusUnauthorized || logins.Load() != 2 || sites.Load() != 2 {
		t.Fatalf("error=%v, logins=%d authenticated sites=%d", err, logins.Load(), sites.Load())
	}
}

func TestAccountChangeRedetectsVersion(t *testing.T) {
	client, _, store, _ := setup(t)
	ctx := context.Background()
	if _, err := client.FollowedCommunities(ctx); err != nil {
		t.Fatal(err)
	}
	var v3Logins atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v3/site":
			if r.Header.Get("Authorization") == "" {
				_, _ = w.Write([]byte(`{"version":"0.19.12"}`))
			} else if r.Header.Get("Authorization") == "Bearer v3-token" {
				_, _ = w.Write([]byte(`{"version":"0.19.12","my_user":{"follows":[]}}`))
			} else {
				t.Error("old token sent to new account")
				w.WriteHeader(http.StatusUnauthorized)
			}
		case "/api/v3/user/login":
			v3Logins.Add(1)
			_, _ = w.Write([]byte(`{"jwt":"v3-token"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	store.mu.Lock()
	store.status.Account = lemmyaccount.Account{InstanceURL: srv.URL, Username: "new", Password: "new"}
	store.mu.Unlock()
	client.Reset()
	if _, err := client.FollowedCommunities(ctx); err != nil || v3Logins.Load() != 1 {
		t.Fatalf("account change: %v, v3 logins=%d", err, v3Logins.Load())
	}
}

// SAFETY TEST: no client error contains the password or a token.
func TestErrorsNeverContainSecrets(t *testing.T) {
	c, l, _, account := setup(t)
	l.loginStatus = http.StatusBadRequest
	l.loginBody = `{"error":"` + secretPassword + `"}` // hostile or buggy server echoing a secret
	err := c.Validate(context.Background(), account)
	if err == nil || strings.Contains(err.Error(), secretPassword) {
		t.Fatalf("error %v leaks the password", err)
	}
	l.loginBody = `{"error":"password"}`
	if err := c.Validate(context.Background(), account); err == nil || strings.Contains(err.Error(), "password") {
		t.Fatalf("error %v leaks an error code that could be a secret", err)
	}
}

func TestUploadImageWithoutAccount(t *testing.T) {
	c := New(&fakeStore{}, nil)
	if _, err := c.UploadImage(context.Background(), "image/png", []byte("image")); !errors.Is(err, lemmyaccount.ErrNotConfigured) {
		t.Fatalf("UploadImage error = %v, want ErrNotConfigured", err)
	}
}

func uploadTestClient(t *testing.T, version string, upload http.HandlerFunc) Client {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v4/site", func(w http.ResponseWriter, r *http.Request) {
		if version != "v4" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{"version":"1.0.0"}`))
	})
	mux.HandleFunc("GET /api/v3/site", func(w http.ResponseWriter, r *http.Request) {
		if version != "v3" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{"version":"0.19.12"}`))
	})
	mux.HandleFunc("POST /api/v4/account/auth/login", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"jwt":"upload-test-token"}`))
	})
	mux.HandleFunc("POST /api/v3/user/login", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"jwt":"upload-test-token"}`))
	})
	mux.HandleFunc("POST /api/v4/image", upload)
	mux.HandleFunc("POST /pictrs/image", upload)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	store := &fakeStore{status: &lemmyaccount.Status{Account: lemmyaccount.Account{
		InstanceURL: srv.URL, Username: "me", Password: secretPassword,
	}}}
	return New(store, nil)
}

func TestUploadImageV3UsesPictrsContract(t *testing.T) {
	var uploads atomic.Int32
	var host string
	c := uploadTestClient(t, "v3", func(w http.ResponseWriter, r *http.Request) {
		uploads.Add(1)
		host = r.Host
		if r.URL.Path != "/pictrs/image" || r.Header.Get("Authorization") != "Bearer upload-test-token" {
			t.Errorf("request = %s %s, auth=%q", r.Method, r.URL.Path, r.Header.Get("Authorization"))
		}
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			t.Errorf("parse multipart: %v", err)
			return
		}
		file, header, err := r.FormFile("images[]")
		if err != nil {
			t.Errorf("FormFile(images[]): %v", err)
			return
		}
		defer file.Close()
		data, err := io.ReadAll(file)
		if err != nil || string(data) != "image-bytes" {
			t.Errorf("uploaded data=%q err=%v", data, err)
		}
		if header.Header.Get("Content-Type") != "image/png" {
			t.Errorf("part content type = %q", header.Header.Get("Content-Type"))
		}
		_, _ = w.Write([]byte(`{"files":[{"file":"stored.png","delete_token":"not-retained"}],"msg":"ok"}`))
	})
	imageURL, err := c.UploadImage(context.Background(), "image/png", []byte("image-bytes"))
	if err != nil || imageURL != "http://"+host+"/pictrs/image/stored.png" {
		t.Fatalf("imageURL=%q err=%v", imageURL, err)
	}
	if uploads.Load() != 1 {
		t.Fatalf("upload requests = %d, want one", uploads.Load())
	}
}

func TestUploadImageV4UsesAuthenticatedImageAPI(t *testing.T) {
	var uploads atomic.Int32
	c := uploadTestClient(t, "v4", func(w http.ResponseWriter, r *http.Request) {
		uploads.Add(1)
		if r.URL.Path != "/api/v4/image" || r.Header.Get("Authorization") != "Bearer upload-test-token" {
			t.Errorf("request = %s %s, auth=%q", r.Method, r.URL.Path, r.Header.Get("Authorization"))
		}
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			t.Errorf("parse multipart: %v", err)
			return
		}
		file, _, err := r.FormFile("image")
		if err != nil {
			t.Errorf("FormFile(image): %v", err)
			return
		}
		defer file.Close()
		data, err := io.ReadAll(file)
		if err != nil || string(data) != "image-bytes" {
			t.Errorf("uploaded data=%q err=%v", data, err)
		}
		_, _ = w.Write([]byte(`{"image_url":"http://` + r.Host + `/api/v4/image/stored.png","filename":"stored.png"}`))
	})
	imageURL, err := c.UploadImage(context.Background(), "image/png", []byte("image-bytes"))
	if err != nil || !strings.HasSuffix(imageURL, "/api/v4/image/stored.png") {
		t.Fatalf("imageURL=%q err=%v", imageURL, err)
	}
	if uploads.Load() != 1 {
		t.Fatalf("upload requests = %d, want one", uploads.Load())
	}
}

func TestUploadImageMapsInstanceSizeLimit(t *testing.T) {
	for name, status := range map[string]int{
		"explicit response limit": http.StatusRequestEntityTooLarge,
		"Pictrs size-limit error": http.StatusBadRequest,
	} {
		t.Run(name, func(t *testing.T) {
			c := uploadTestClient(t, "v4", func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(status)
				if status == http.StatusBadRequest {
					_, _ = w.Write([]byte(`{"error":"pictrs_invalid_image_upload","message":"image exceeds max file size"}`))
				}
			})
			_, err := c.UploadImage(context.Background(), "image/png", []byte("image-bytes"))
			if !errors.Is(err, ErrImageTooLarge) {
				t.Fatalf("UploadImage error = %v, want ErrImageTooLarge", err)
			}
		})
	}
}

func TestUploadImageRejectsURLOutsideInstance(t *testing.T) {
	c := uploadTestClient(t, "v4", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"image_url":"https://other.example/api/v4/image/stored.png","filename":"stored.png"}`))
	})
	if _, err := c.UploadImage(context.Background(), "image/png", []byte("image-bytes")); !errors.Is(err, ErrInvalidResponse) {
		t.Fatalf("UploadImage error = %v, want ErrInvalidResponse", err)
	}
}

// postServer is a v4 instance whose POST /post replies with the given status and body.
func postServer(t *testing.T, status int, header http.Header, body string, posts *atomic.Int32, got *[]byte) (Client, *lemmy, *fakeStore) {
	t.Helper()
	l := &lemmy{version: "1.0.0"}
	mux := http.NewServeMux()
	mux.Handle("/", l.handler())
	mux.HandleFunc("POST /api/v4/post", func(w http.ResponseWriter, r *http.Request) {
		posts.Add(1)
		if r.Header.Get("Authorization") == "" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		*got, _ = io.ReadAll(r.Body)
		for k, v := range header {
			w.Header()[k] = v
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	store := &fakeStore{status: &lemmyaccount.Status{Account: lemmyaccount.Account{InstanceURL: srv.URL, Username: "me", Password: secretPassword}}}
	return New(store, nil), l, store
}

func TestCreatePostSendsOnceAndParsesResult(t *testing.T) {
	var posts atomic.Int32
	var sent []byte
	c, _, _ := postServer(t, 200, nil, `{"post_view":{"post":{"id":42,"ap_id":"https://lemmy.test/post/42"}}}`, &posts, &sent)
	res, err := c.CreatePost(context.Background(), NewPost{Title: "T", CommunityID: 7, URL: "https://example.com", NSFW: true})
	if err != nil || res != (PostResult{ID: 42, URL: "https://lemmy.test/post/42"}) {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	if posts.Load() != 1 {
		t.Fatalf("posts = %d", posts.Load())
	}
	if string(sent) != `{"name":"T","community_id":7,"url":"https://example.com","nsfw":true}` {
		t.Fatalf("body = %s", sent)
	}
}

// SAFETY TEST: create-post sends exactly one request for every outcome and never retries.
func TestCreatePostIsNeverRetried(t *testing.T) {
	cases := map[string]struct {
		status int
		header http.Header
		body   string
		check  func(error) bool
	}{
		"unauthorized": {401, nil, `{"error":"not_logged_in"}`, func(err error) bool {
			var e *APIError
			return errors.As(err, &e) && e.Status == 401
		}},
		"client error": {400, nil, `{"error":"locked"}`, func(err error) bool {
			var e *APIError
			return errors.As(err, &e) && e.Code == "locked"
		}},
		"rate limited": {429, http.Header{"Retry-After": {"7200"}}, ``, func(err error) bool {
			var e *RateLimitedError
			return errors.As(err, &e) && e.RetryAfter == 2*time.Hour
		}},
		"server error": {503, nil, ``, func(err error) bool { return errors.Is(err, ErrUnreachable) }},
		"not json":     {200, nil, `<html>`, func(err error) bool { return errors.Is(err, ErrInvalidResponse) }},
		"no url":       {200, nil, `{"post_view":{"post":{"id":42}}}`, func(err error) bool { return errors.Is(err, ErrInvalidResponse) }},
		"no id":        {200, nil, `{"post_view":{"post":{"ap_id":"https://lemmy.test/post/1"}}}`, func(err error) bool { return errors.Is(err, ErrInvalidResponse) }},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			var posts atomic.Int32
			var sent []byte
			c, _, _ := postServer(t, tc.status, tc.header, tc.body, &posts, &sent)
			_, err := c.CreatePost(context.Background(), NewPost{Title: "T", CommunityID: 7})
			if err == nil || !tc.check(err) {
				t.Fatalf("err = %v", err)
			}
			if posts.Load() != 1 {
				t.Fatalf("posts = %d, want exactly 1", posts.Load())
			}
		})
	}
}

// SAFETY TEST: a create-post timeout is not retried.
func TestCreatePostTimeoutIsNotRetried(t *testing.T) {
	var posts atomic.Int32
	l := &lemmy{version: "1.0.0"}
	mux := http.NewServeMux()
	mux.Handle("/", l.handler())
	mux.HandleFunc("POST /api/v4/post", func(w http.ResponseWriter, r *http.Request) {
		posts.Add(1)
		_, _ = io.Copy(io.Discard, r.Body) // lets the server notice the client hanging up
		<-r.Context().Done()
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	store := &fakeStore{status: &lemmyaccount.Status{Account: lemmyaccount.Account{InstanceURL: srv.URL, Username: "me", Password: secretPassword}}}
	c := New(store, &http.Client{Timeout: 100 * time.Millisecond})
	if _, err := c.CreatePost(context.Background(), NewPost{Title: "T", CommunityID: 7}); !errors.Is(err, ErrUnreachable) {
		t.Fatalf("err = %v", err)
	}
	if posts.Load() != 1 {
		t.Fatalf("posts = %d, want exactly 1", posts.Load())
	}
}

func TestCreatePostWithoutAccount(t *testing.T) {
	c := New(&fakeStore{}, nil)
	if _, err := c.CreatePost(context.Background(), NewPost{}); !errors.Is(err, lemmyaccount.ErrNotConfigured) {
		t.Fatalf("err = %v", err)
	}
}

func TestUploadsGetLongerTimeoutOnlyForDefaultClient(t *testing.T) {
	def := New(&fakeStore{}, nil).(*httpClient)
	if def.http.Timeout != DefaultTimeout || def.upload.Timeout != UploadTimeout {
		t.Fatalf("default client timeouts = %v, %v", def.http.Timeout, def.upload.Timeout)
	}
	custom := New(&fakeStore{}, &http.Client{Timeout: time.Second}).(*httpClient)
	if custom.upload.Timeout != time.Second {
		t.Fatalf("custom upload timeout = %v", custom.upload.Timeout)
	}
}
