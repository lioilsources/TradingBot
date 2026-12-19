package api

import (
	"compress/gzip"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/lioilsources/TradingBot/internal/store/db"
)

func (s *Server) time(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, 200, map[string]time.Time{"now": s.Clock.Now()})
}

type heartbeatReq struct {
	Host       string          `json:"host"`
	Payload    json.RawMessage `json:"payload"`
	BootReport json.RawMessage `json:"boot_report"`
}

func (s *Server) heartbeat(w http.ResponseWriter, r *http.Request) {
	var req heartbeatReq
	if err := decode(r, &req); err != nil || req.Host == "" {
		writeErr(w, 400, "host and payload required")
		return
	}
	if len(req.Payload) == 0 {
		req.Payload = json.RawMessage("{}")
	}
	var boot []byte
	if len(req.BootReport) > 0 && string(req.BootReport) != "null" {
		boot = req.BootReport
	}
	if err := s.Store.Q.InsertHeartbeat(r.Context(), db.InsertHeartbeatParams{
		Host: req.Host, Ts: s.Clock.Now(), Payload: req.Payload, BootReport: boot,
	}); err != nil {
		s.internal(w, r, err)
		return
	}
	w.WriteHeader(204)
}

type jobResp struct {
	ID       int64           `json:"id"`
	Kind     string          `json:"kind"`
	Payload  json.RawMessage `json:"payload"`
	Attempts int32           `json:"attempts"`
	RunAfter time.Time       `json:"run_after"`
}

func (s *Server) leaseJob(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Worker string   `json:"worker"`
		Kinds  []string `json:"kinds"`
		LeaseS int      `json:"lease_s"`
	}
	if err := decode(r, &req); err != nil || req.Worker == "" || len(req.Kinds) == 0 {
		writeErr(w, 400, "worker and kinds required")
		return
	}
	j, err := s.Queue.Lease(r.Context(), req.Worker, req.Kinds, leaseDur(req.LeaseS))
	if err != nil {
		s.internal(w, r, err)
		return
	}
	if j == nil {
		w.WriteHeader(204)
		return
	}
	writeJSON(w, 200, jobResp{ID: j.ID, Kind: j.Kind, Payload: j.Payload, Attempts: j.Attempts, RunAfter: j.RunAfter})
}

func leaseDur(sec int) time.Duration {
	if sec < 30 {
		sec = 30
	}
	if sec > 3600 {
		sec = 3600
	}
	return time.Duration(sec) * time.Second
}

func (s *Server) extendJob(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	var req struct {
		Worker string `json:"worker"`
		LeaseS int    `json:"lease_s"`
	}
	if err != nil || decode(r, &req) != nil {
		writeErr(w, 400, "bad request")
		return
	}
	ok, err := s.Queue.Extend(r.Context(), id, req.Worker, leaseDur(req.LeaseS))
	s.jobDone(w, r, ok, err)
}

func (s *Server) completeJob(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	var req struct {
		Worker string          `json:"worker"`
		Result json.RawMessage `json:"result"`
	}
	if err != nil || decode(r, &req) != nil {
		writeErr(w, 400, "bad request")
		return
	}
	if len(req.Result) == 0 {
		req.Result = json.RawMessage("{}")
	}
	ok, err := s.Queue.Complete(r.Context(), id, req.Worker, req.Result)
	s.jobDone(w, r, ok, err)
}

func (s *Server) failJob(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	var req struct {
		Worker string `json:"worker"`
		Error  string `json:"error"`
	}
	if err != nil || decode(r, &req) != nil {
		writeErr(w, 400, "bad request")
		return
	}
	j, err := s.Store.Q.GetJob(r.Context(), id)
	if err != nil {
		writeErr(w, 404, "no such job")
		return
	}
	ok, err := s.Queue.Fail(r.Context(), id, req.Worker, j.Attempts, req.Error)
	s.jobDone(w, r, ok, err)
}

func (s *Server) jobDone(w http.ResponseWriter, r *http.Request, ok bool, err error) {
	switch {
	case err != nil:
		s.internal(w, r, err)
	case !ok:
		writeErr(w, 409, "lease lost")
	default:
		w.WriteHeader(204)
	}
}

func (s *Server) sentimentTodo(w http.ResponseWriter, r *http.Request) {
	since, err := parseTime(r.URL.Query().Get("since"), s.Clock.Now().Add(-30*24*time.Hour))
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 || limit > 500 {
		limit = 500
	}
	rows, err := s.Store.Q.ArticlesNeedingSentiment(r.Context(), db.ArticlesNeedingSentimentParams{FirstSeenAt: since, Limit: int32(limit)})
	if err != nil {
		s.internal(w, r, err)
		return
	}
	if rows == nil {
		rows = []db.ArticlesNeedingSentimentRow{}
	}
	writeJSON(w, 200, rows)
}

func (s *Server) setSentiment(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Scores []struct {
			ID    int64   `json:"id"`
			Score float32 `json:"score"`
		} `json:"scores"`
	}
	if err := decode(r, &req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	var n int64
	for _, sc := range req.Scores {
		if sc.Score < -1 || sc.Score > 1 {
			writeErr(w, 400, fmt.Sprintf("score out of range for %d", sc.ID))
			return
		}
		k, err := s.Store.Q.SetArticleSentiment(r.Context(), db.SetArticleSentimentParams{ID: sc.ID, SentScore: &sc.Score})
		if err != nil {
			s.internal(w, r, err)
			return
		}
		n += k
	}
	writeJSON(w, 200, map[string]int64{"updated": n})
}

func (s *Server) prices(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	inst := q.Get("instrument")
	provider := q.Get("provider")
	if provider == "" {
		provider = "dukascopy"
	}
	from, err1 := parseTime(q.Get("from"), time.Time{})
	to, err2 := parseTime(q.Get("to"), s.Clock.Now())
	if inst == "" || err1 != nil || err2 != nil || from.IsZero() || !to.After(from) || to.Sub(from) > 800*24*time.Hour {
		writeErr(w, 400, "instrument, from < to (max 800 days) required")
		return
	}
	rows, err := s.Store.Pool.Query(r.Context(),
		`SELECT ts, bid_c, ask_c, mid_c, n_ticks FROM price_bars
		 WHERE instrument = $1 AND provider = $2 AND ts >= $3 AND ts < $4 ORDER BY ts`, inst, provider, from, to)
	if err != nil {
		s.internal(w, r, err)
		return
	}
	defer rows.Close()
	w.Header().Set("Content-Type", "text/csv")
	var out io.Writer = w
	if strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
		w.Header().Set("Content-Encoding", "gzip")
		gz := gzip.NewWriter(w)
		defer gz.Close()
		out = gz
	}
	cw := csv.NewWriter(out)
	_ = cw.Write([]string{"ts", "bid_c", "ask_c", "mid_c", "n_ticks"})
	f := func(p *float64) string {
		if p == nil {
			return ""
		}
		return strconv.FormatFloat(*p, 'g', -1, 64)
	}
	for rows.Next() {
		var ts time.Time
		var bid, ask *float64
		var mid float64
		var n int32
		if err := rows.Scan(&ts, &bid, &ask, &mid, &n); err != nil {
			s.Log.Error("prices scan", "err", err)
			return
		}
		_ = cw.Write([]string{ts.UTC().Format(time.RFC3339), f(bid), f(ask), f(&mid), strconv.Itoa(int(n))})
	}
	cw.Flush()
	if err := rows.Err(); err != nil {
		s.Log.Error("prices rows", "err", err)
	}
}

func (s *Server) volLevel(w http.ResponseWriter, r *http.Request) {
	rows, err := s.Store.Pool.Query(r.Context(), `SELECT date::text, level FROM vol_level WHERE instrument = $1 ORDER BY date`, r.URL.Query().Get("instrument"))
	if err != nil {
		s.internal(w, r, err)
		return
	}
	type row struct {
		Date  string  `json:"date"`
		Level float64 `json:"level"`
	}
	out, err := pgx.CollectRows(rows, pgx.RowToStructByPos[row])
	if err != nil {
		s.internal(w, r, err)
		return
	}
	if out == nil {
		out = []row{}
	}
	writeJSON(w, 200, out)
}

var safeName = regexp.MustCompile(`^[A-Za-z0-9_+-][A-Za-z0-9._+-]{0,79}$`) // "+" for versions like 2026-12-19+abc123

type artifactMeta struct {
	RunID   string          `json:"run_id"`
	Kind    string          `json:"kind"`
	Version string          `json:"version"`
	Metrics json.RawMessage `json:"metrics"`
	Status  string          `json:"status"`
}

func (s *Server) uploadArtifact(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 2<<30)
	mr, err := r.MultipartReader()
	if err != nil {
		writeErr(w, 400, "multipart required")
		return
	}
	var meta artifactMeta
	var path, sum string
	for {
		part, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		switch part.FormName() {
		case "meta":
			if err := json.NewDecoder(part).Decode(&meta); err != nil {
				writeErr(w, 400, "bad meta")
				return
			}
		case "file":
			if !safeName.MatchString(meta.Kind) || !safeName.MatchString(meta.Version) || !safeName.MatchString(meta.RunID) {
				writeErr(w, 400, "meta part must come first with safe run_id, kind, version")
				return
			}
			path, sum, err = s.saveArtifact(meta, part)
			if err != nil {
				s.internal(w, r, err)
				return
			}
		}
	}
	if path == "" {
		writeErr(w, 400, "file part missing")
		return
	}
	if meta.Status == "" {
		meta.Status = "shadow"
	}
	if len(meta.Metrics) == 0 {
		meta.Metrics = json.RawMessage("{}")
	}
	now := s.Clock.Now()
	id, err := s.Store.Q.InsertModelArtifact(r.Context(), db.InsertModelArtifactParams{
		RunID: meta.RunID, Kind: meta.Kind, Version: meta.Version, Path: path, Sha256: sum,
		Metrics: meta.Metrics, Status: meta.Status, ValidFrom: now, CreatedAt: now,
	})
	if err != nil {
		s.internal(w, r, err)
		return
	}
	writeJSON(w, 200, map[string]any{"id": id, "sha256": sum})
}

func (s *Server) saveArtifact(m artifactMeta, src io.Reader) (string, string, error) {
	dir := filepath.Join(s.ArtifactDir, m.RunID, m.Kind)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return "", "", fmt.Errorf("mkdir: %w", err)
	}
	final := filepath.Join(dir, m.Version)
	tmp, err := os.CreateTemp(dir, ".upload-*")
	if err != nil {
		return "", "", fmt.Errorf("tmp: %w", err)
	}
	defer os.Remove(tmp.Name())
	h := sha256.New()
	if _, err := io.Copy(io.MultiWriter(tmp, h), src); err != nil {
		tmp.Close()
		return "", "", fmt.Errorf("write: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return "", "", fmt.Errorf("close: %w", err)
	}
	if err := os.Rename(tmp.Name(), final); err != nil {
		return "", "", fmt.Errorf("rename: %w", err)
	}
	return final, hex.EncodeToString(h.Sum(nil)), nil
}

func (s *Server) latestArtifact(w http.ResponseWriter, r *http.Request) {
	run := r.URL.Query().Get("run_id")
	if run == "" {
		run = "live"
	}
	a, err := s.Store.Q.LatestArtifact(r.Context(), db.LatestArtifactParams{RunID: run, Kind: r.URL.Query().Get("kind"), ValidFrom: s.Clock.Now()})
	if errors.Is(err, pgx.ErrNoRows) {
		writeErr(w, 404, "no artifact")
		return
	}
	if err != nil {
		s.internal(w, r, err)
		return
	}
	writeJSON(w, 200, a)
}

func (s *Server) artifactFile(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeErr(w, 400, "bad id")
		return
	}
	a, err := s.Store.Q.GetArtifact(r.Context(), id)
	if err != nil {
		writeErr(w, 404, "no artifact")
		return
	}
	http.ServeFile(w, r, a.Path)
}

func (s *Server) venueHolidays(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Rows []struct {
			Venue string `json:"venue"`
			Date  string `json:"date"`
			Kind  string `json:"kind"`
			Note  string `json:"note"`
		} `json:"rows"`
	}
	if err := decode(r, &req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	tx, err := s.Store.Pool.Begin(r.Context())
	if err != nil {
		s.internal(w, r, err)
		return
	}
	defer tx.Rollback(r.Context()) //nolint:errcheck
	n := 0
	for _, h := range req.Rows {
		// Manual overrides (note prefixed "override:") win over library data.
		ct, err := tx.Exec(r.Context(), `INSERT INTO venue_holidays (venue, date, kind, note) VALUES ($1, $2::date, $3, $4)
			ON CONFLICT (venue, date) DO UPDATE SET kind = EXCLUDED.kind, note = EXCLUDED.note
			WHERE venue_holidays.note NOT LIKE 'override:%'`, h.Venue, h.Date, h.Kind, h.Note)
		if err != nil {
			writeErr(w, 400, fmt.Sprintf("row %s %s: %v", h.Venue, h.Date, err))
			return
		}
		n += int(ct.RowsAffected())
	}
	if err := tx.Commit(r.Context()); err != nil {
		s.internal(w, r, err)
		return
	}
	writeJSON(w, 200, map[string]int{"upserted": n})
}

// venues reads exchange_calendar codes from config, joined with DB venues.
func (s *Server) venues(w http.ResponseWriter, r *http.Request) {
	rows, err := s.Store.Pool.Query(r.Context(), `SELECT id, tz, kind FROM venues ORDER BY id`)
	if err != nil {
		s.internal(w, r, err)
		return
	}
	type row struct {
		ID       string `json:"id"`
		TZ       string `json:"tz"`
		Kind     string `json:"kind"`
		Calendar string `json:"exchange_calendar"`
	}
	out := []row{}
	for rows.Next() {
		var v row
		if err := rows.Scan(&v.ID, &v.TZ, &v.Kind); err != nil {
			s.internal(w, r, err)
			return
		}
		v.Calendar = s.Calendars[v.ID]
		out = append(out, v)
	}
	writeJSON(w, 200, out)
}

func (s *Server) status(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	q, err := s.Store.Q.QueueStats(ctx)
	if err != nil {
		s.internal(w, r, err)
		return
	}
	hb, err := s.Store.Q.LastHeartbeats(ctx)
	if err != nil {
		s.internal(w, r, err)
		return
	}
	fh, err := s.Store.Q.FeedHealthSummary(ctx, s.Clock.Now().Add(-24*time.Hour))
	if err != nil {
		s.internal(w, r, err)
		return
	}
	writeJSON(w, 200, map[string]any{"now": s.Clock.Now(), "queue": q, "heartbeats": hb, "feeds": fh})
}
