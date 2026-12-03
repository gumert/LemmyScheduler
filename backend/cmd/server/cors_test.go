package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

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
