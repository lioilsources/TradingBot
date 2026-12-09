// Package api is the REST surface for workers and the dashboard (docs/API.md).
package api

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/lioilsources/TradingBot/internal/clock"
	"github.com/lioilsources/TradingBot/internal/queue"
	"github.com/lioilsources/TradingBot/internal/store"
)

// Server holds dependencies of the HTTP handlers.
type Server struct {
	Store       *store.Store
	Queue       *queue.Queue
	Clock       clock.Clock
	AdminToken  string
	WorkerToken string
	ArtifactDir string
	Log         *slog.Logger
	Calendars   map[string]string // venue id -> exchange_calendars code
}

// Handler builds the router.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok")) })
	w := s.auth(false)
	a := s.auth(true)
	mux.Handle("GET /v1/time", w(http.HandlerFunc(s.time)))
	mux.Handle("POST /v1/heartbeat", w(http.HandlerFunc(s.heartbeat)))
	mux.Handle("POST /v1/jobs/lease", w(http.HandlerFunc(s.leaseJob)))
	mux.Handle("POST /v1/jobs/{id}/extend", w(http.HandlerFunc(s.extendJob)))
	mux.Handle("POST /v1/jobs/{id}/complete", w(http.HandlerFunc(s.completeJob)))
	mux.Handle("POST /v1/jobs/{id}/fail", w(http.HandlerFunc(s.failJob)))
	mux.Handle("GET /v1/articles/sentiment-todo", w(http.HandlerFunc(s.sentimentTodo)))
	mux.Handle("POST /v1/articles/sentiment", w(http.HandlerFunc(s.setSentiment)))
	mux.Handle("GET /v1/prices", w(http.HandlerFunc(s.prices)))
	mux.Handle("GET /v1/vol-level", w(http.HandlerFunc(s.volLevel)))
	mux.Handle("POST /v1/artifacts", w(http.HandlerFunc(s.uploadArtifact)))
	mux.Handle("GET /v1/artifacts/latest", w(http.HandlerFunc(s.latestArtifact)))
	mux.Handle("GET /v1/artifacts/{id}/file", w(http.HandlerFunc(s.artifactFile)))
	mux.Handle("POST /v1/venue-holidays", w(http.HandlerFunc(s.venueHolidays)))
	mux.Handle("GET /v1/venues", w(http.HandlerFunc(s.venues)))
	mux.Handle("GET /v1/admin/status", a(http.HandlerFunc(s.status)))
	return s.logRequests(mux)
}

// auth checks the bearer token; admin routes accept only ADMIN_TOKEN.
func (s *Server) auth(adminOnly bool) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			tok, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
			if !ok || tok == "" {
				writeErr(w, http.StatusUnauthorized, "missing bearer token")
				return
			}
			if eq(tok, s.AdminToken) || (!adminOnly && eq(tok, s.WorkerToken)) {
				next.ServeHTTP(w, r)
				return
			}
			writeErr(w, http.StatusForbidden, "token not allowed")
		})
	}
}

func eq(a, b string) bool {
	return b != "" && subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

func (s *Server) logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := s.Clock.Now()
		sw := &statusWriter{ResponseWriter: w, code: 200}
		next.ServeHTTP(sw, r)
		if r.URL.Path != "/healthz" {
			s.Log.Debug("http", "method", r.Method, "path", r.URL.Path, "code", sw.code, "ms", s.Clock.Now().Sub(start).Milliseconds())
		}
	})
}

type statusWriter struct {
	http.ResponseWriter
	code int
}

func (w *statusWriter) WriteHeader(c int) { w.code = c; w.ResponseWriter.WriteHeader(c) }

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

// internal logs the error and hides details from the client.
func (s *Server) internal(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, context.Canceled) {
		return
	}
	s.Log.Error("handler", "path", r.URL.Path, "err", err)
	writeErr(w, http.StatusInternalServerError, "internal error")
}

func decode(r *http.Request, v any) error {
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 8<<20))
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("bad json: %w", err)
	}
	return nil
}

func pathID(r *http.Request) (int64, error) {
	return strconv.ParseInt(r.PathValue("id"), 10, 64)
}

func parseTime(v string, def time.Time) (time.Time, error) {
	if v == "" {
		return def, nil
	}
	t, err := time.Parse(time.RFC3339, v)
	if err != nil {
		return t, fmt.Errorf("bad time %q: %w", v, err)
	}
	return t.UTC(), nil
}
