package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestMuxHealthz(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	res := httptest.NewRecorder()

	newMux(noEnv, nil, nil, nil, nil).ServeHTTP(res, req)

	if res.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", res.Code, http.StatusOK)
	}
	if got, want := res.Header().Get("Content-Type"), "application/json"; got != want {
		t.Fatalf("Content-Type = %q, want %q", got, want)
	}
	if got, want := res.Body.String(), `{"status":"ok"}`; got != want {
		t.Fatalf("body = %q, want %q", got, want)
	}
}

func TestMuxRejectsUnroutedRequests(t *testing.T) {
	tests := []struct {
		name   string
		method string
		path   string
		want   int
	}{
		{"wrong method", http.MethodPost, "/healthz", http.StatusMethodNotAllowed},
		{"unknown path", http.MethodGet, "/nope", http.StatusNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(tt.method, tt.path, nil)
			res := httptest.NewRecorder()

			newMux(noEnv, nil, nil, nil, nil).ServeHTTP(res, req)

			if res.Code != tt.want {
				t.Fatalf("status = %d, want %d", res.Code, tt.want)
			}
		})
	}
}

func TestImagePreflight(t *testing.T) {
	req := httptest.NewRequest(http.MethodOptions, "/scheduled-posts/1/images", nil)
	req.Header.Set("Origin", "http://localhost:3000")
	req.Header.Set("Access-Control-Request-Method", "POST")
	req.Header.Set("Access-Control-Request-Headers", "content-type")
	res := httptest.NewRecorder()
	newMux(noEnv, nil, nil, nil, nil).ServeHTTP(res, req)
	if res.Code != http.StatusNoContent || res.Header().Get("Access-Control-Allow-Origin") != "http://localhost:3000" {
		t.Fatalf("image preflight = %d, headers %v", res.Code, res.Header())
	}
}

func TestNewServerSetsTimeouts(t *testing.T) {
	srv := newServer(":0", noEnv, nil, nil, nil, nil)
	if srv.ReadHeaderTimeout == 0 || srv.ReadTimeout == 0 || srv.WriteTimeout == 0 || srv.IdleTimeout == 0 {
		t.Fatalf("server timeouts must all be set: %+v", srv)
	}
}

const rpcPath = "/lemmyscheduler.v1.LemmyAccountService/GetAccountStatus"

func TestMuxRPCPreflightHonorsCORSAllowedOrigin(t *testing.T) {
	override := func(key string) string {
		if key == "CORS_ALLOWED_ORIGIN" {
			return "https://scheduler.example"
		}
		return ""
	}
	tests := []struct {
		name   string
		getenv func(string) string
		origin string
		want   int
	}{
		{"default allows localhost:3000", noEnv, "http://localhost:3000", http.StatusNoContent},
		{"default rejects other origin", noEnv, "https://scheduler.example", http.StatusForbidden},
		{"override allows configured origin", override, "https://scheduler.example", http.StatusNoContent},
		{"override rejects default origin", override, "http://localhost:3000", http.StatusForbidden},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodOptions, rpcPath, nil)
			req.Header.Set("Origin", tt.origin)
			req.Header.Set("Access-Control-Request-Method", "POST")
			res := httptest.NewRecorder()

			newMux(tt.getenv, nil, nil, nil, nil).ServeHTTP(res, req)

			if res.Code != tt.want {
				t.Fatalf("status = %d, want %d", res.Code, tt.want)
			}
		})
	}
}
