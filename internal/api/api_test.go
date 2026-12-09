package api

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/lioilsources/TradingBot/internal/clock"
)

func testServer() *Server {
	return &Server{
		Clock:       clock.NewManual(time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC), clock.Sim),
		AdminToken:  "admin",
		WorkerToken: "worker",
		Log:         slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
}

func TestAuth(t *testing.T) {
	h := testServer().Handler()
	cases := []struct {
		path, tok string
		want      int
	}{
		{"/healthz", "", 200},
		{"/v1/time", "", 401},
		{"/v1/time", "nope", 403},
		{"/v1/time", "worker", 200},
		{"/v1/time", "admin", 200},
		{"/v1/admin/status", "worker", 403},
	}
	for _, c := range cases {
		req := httptest.NewRequest(http.MethodGet, c.path, nil)
		if c.tok != "" {
			req.Header.Set("Authorization", "Bearer "+c.tok)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != c.want {
			t.Errorf("%s with %q: got %d, want %d", c.path, c.tok, rec.Code, c.want)
		}
	}
}

func TestEmptyTokenNeverMatches(t *testing.T) {
	s := testServer()
	s.WorkerToken = ""
	h := s.Handler()
	req := httptest.NewRequest(http.MethodGet, "/v1/time", nil)
	req.Header.Set("Authorization", "Bearer ")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code == 200 {
		t.Fatal("empty token accepted")
	}
}

func TestLeaseDurClamp(t *testing.T) {
	if leaseDur(0) != 30*time.Second || leaseDur(99999) != time.Hour || leaseDur(600) != 10*time.Minute {
		t.Fatal("clamp")
	}
}
