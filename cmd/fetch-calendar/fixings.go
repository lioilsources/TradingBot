package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/lioilsources/TradingBot/internal/config"
	"github.com/lioilsources/TradingBot/internal/store/db"
)

// fixingTimes maps venue|instrument|slot to the local HH:MM of venues.yaml.
type fixingTimes struct {
	times map[string]string
	locs  map[string]*time.Location
}

func newFixingTimes(vs []config.Venue) fixingTimes {
	f := fixingTimes{times: map[string]string{}, locs: map[string]*time.Location{}}
	for _, v := range vs {
		if loc, err := time.LoadLocation(v.TZ); err == nil {
			f.locs[v.ID] = loc
		}
		for _, fx := range v.Fixings {
			f.times[v.ID+"|"+fx.Instrument+"|"+fx.Slot] = fx.Time
		}
	}
	return f
}

// row builds a fixings row; ts is the configured local slot time on date.
func (f fixingTimes) row(venue, instrument, slot, date string, value float64, currency, unit string) (db.UpsertFixingParams, error) {
	d, err := pgDate(date)
	if err != nil {
		return db.UpsertFixingParams{}, err
	}
	p := db.UpsertFixingParams{Venue: venue, Instrument: instrument, Date: d, Slot: slot, Value: value, Currency: currency, Unit: unit}
	if hm, ok := f.times[venue+"|"+instrument+"|"+slot]; ok && f.locs[venue] != nil {
		if t, err := time.ParseInLocation("2006-01-02 15:04", date+" "+hm, f.locs[venue]); err == nil {
			u := t.UTC()
			p.Ts = &u
		}
	}
	return p, nil
}

func (s *svc) upsertFixings(ctx context.Context, src string, rows []db.UpsertFixingParams) int {
	n := 0
	for _, r := range rows {
		if err := s.st.Q.UpsertFixing(ctx, r); err != nil {
			s.log.Error("fixing upsert", "source", src, "instrument", r.Instrument, "err", err)
			continue
		}
		n++
	}
	return n
}

// setupDaily registers the daily fixing jobs.
func (s *svc) setupDaily(lbma bool) error {
	sha, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		return fmt.Errorf("load Asia/Shanghai: %w", err)
	}
	lon, err := time.LoadLocation("Europe/London")
	if err != nil {
		return fmt.Errorf("load Europe/London: %w", err)
	}
	s.daily = []*daily{
		{name: "ccpr", loc: sha, at: 9*60 + 16, until: 12 * 60, retry: 10 * time.Minute,
			tradingDay: s.tradingDay("CFETS", 10*time.Hour),
			run:        func(ctx context.Context, day time.Time) (bool, error) { return s.fetchCCPR(ctx, day, day) }},
		{name: "sge_benchmark", loc: sha, at: 14*60 + 30, until: 18 * 60, retry: 15 * time.Minute,
			tradingDay: s.tradingDay("SGE", 10*time.Hour),
			run:        s.fetchSGE},
	}
	if lbma {
		s.daily = append(s.daily, &daily{name: "lbma", loc: lon, at: 15*60 + 30, until: 20 * 60, retry: time.Hour,
			tradingDay: func(day time.Time) bool { return day.Weekday() != time.Saturday && day.Weekday() != time.Sunday },
			run:        s.fetchLBMA})
	}
	return nil
}

// tradingDay reports whether venue is open at local day + off.
func (s *svc) tradingDay(venue string, off time.Duration) func(time.Time) bool {
	return func(day time.Time) bool {
		ok, err := s.cal.IsOpen(venue, day.Add(off))
		return err == nil && ok
	}
}

// backfill fills the last days once at start; failures are only logged.
func (s *svc) backfill(ctx context.Context) {
	sha, _ := time.LoadLocation("Asia/Shanghai")
	now := s.clk.Now().In(sha)
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, sha)
	if _, err := s.fetchCCPR(ctx, today.AddDate(0, 0, -14), today); err != nil {
		s.log.Error("ccpr backfill", "err", err)
	}
	for d := today.AddDate(0, 0, -7); d.Before(today); d = d.AddDate(0, 0, 1) {
		if !s.tradingDay("SGE", 10*time.Hour)(d) {
			continue
		}
		if _, err := s.fetchSGE(ctx, d); err != nil {
			s.log.Error("sge backfill", "day", d.Format("2006-01-02"), "err", err)
		}
	}
}

// --- PBoC central parity (chinamoney.com.cn) ---

// ccprURL is the JSON endpoint behind the CCPR history page (verified
// 2026-12-09, POST, records[].date + values[0] for currency=USD/CNY). The
// 16:30 onshore close (USDCNY_CLOSE) has no free endpoint found; not fetched.
const ccprURL = "https://www.chinamoney.com.cn/ags/ms/cm-u-bk-ccpr/CcprHisNew"

type ccprResp struct {
	Head struct {
		RepCode string `json:"rep_code"`
	} `json:"head"`
	Records []struct {
		Date   string   `json:"date"`
		Values []string `json:"values"`
	} `json:"records"`
}

func decodeCCPR(b []byte, f fixingTimes) ([]db.UpsertFixingParams, error) {
	var r ccprResp
	if err := json.Unmarshal(b, &r); err != nil {
		return nil, fmt.Errorf("decode ccpr: %w", err)
	}
	if r.Head.RepCode != "200" {
		return nil, fmt.Errorf("ccpr rep_code %q", r.Head.RepCode)
	}
	out := make([]db.UpsertFixingParams, 0, len(r.Records))
	for _, rec := range r.Records {
		if len(rec.Values) == 0 {
			continue
		}
		v, err := strconv.ParseFloat(strings.TrimSpace(rec.Values[0]), 64)
		if err != nil {
			return nil, fmt.Errorf("ccpr %s value %q: %w", rec.Date, rec.Values[0], err)
		}
		row, err := f.row("CFETS", "USDCNY_FIX", "FIX", rec.Date, v, "CNY", "per USD")
		if err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, nil
}

// fetchCCPR upserts parities in [from, to]; done when to's value is present.
func (s *svc) fetchCCPR(ctx context.Context, from, to time.Time) (bool, error) {
	q := url.Values{
		"startDate": {from.Format("2006-01-02")}, "endDate": {to.Format("2006-01-02")},
		"currency": {"USD/CNY"}, "pageNum": {"1"}, "pageSize": {"50"},
	}
	resp, b, err := s.get(ctx, http.MethodPost, ccprURL+"?"+q.Encode(), nil)
	if err != nil {
		return false, err
	}
	if resp.StatusCode != http.StatusOK {
		return false, fmt.Errorf("ccpr status %d", resp.StatusCode)
	}
	rows, err := decodeCCPR(b, s.fix)
	if err != nil {
		return false, err
	}
	s.upsertFixings(ctx, "ccpr", rows)
	return hasDate(rows, to), nil
}

func hasDate(rows []db.UpsertFixingParams, day time.Time) bool {
	key := day.Format("2006-01-02")
	for _, r := range rows {
		if r.Date.Time.Format("2006-01-02") == key {
			return true
		}
	}
	return false
}

// --- SGE benchmark via akshare-sidecar ---

type sgeRow struct {
	Slot     string  `json:"slot"`
	Value    float64 `json:"value"`
	Currency string  `json:"currency"`
	Unit     string  `json:"unit"`
}

func decodeSGE(b []byte, date string, f fixingTimes) ([]db.UpsertFixingParams, error) {
	var rs []sgeRow
	if err := json.Unmarshal(b, &rs); err != nil {
		return nil, fmt.Errorf("decode sge benchmark: %w", err)
	}
	var out []db.UpsertFixingParams
	for _, r := range rs {
		if (r.Slot != "AM" && r.Slot != "PM") || r.Value <= 0 {
			continue
		}
		row, err := f.row("SGE", "SGE_AU_BENCH", r.Slot, date, r.Value, r.Currency, r.Unit)
		if err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, nil
}

// fetchSGE upserts the day's benchmark; done when the PM slot is present.
func (s *svc) fetchSGE(ctx context.Context, day time.Time) (bool, error) {
	date := day.Format("2006-01-02")
	resp, b, err := s.get(ctx, http.MethodGet, strings.TrimRight(s.env.AkshareURL, "/")+"/sge/benchmark?date="+date, nil)
	if err != nil {
		return false, err
	}
	if resp.StatusCode != http.StatusOK {
		return false, fmt.Errorf("sge benchmark status %d", resp.StatusCode)
	}
	rows, err := decodeSGE(b, date, s.fix)
	if err != nil {
		return false, err
	}
	s.upsertFixings(ctx, "sge", rows)
	for _, r := range rows {
		if r.Slot == "PM" {
			return true, nil
		}
	}
	return false, nil
}

// --- LBMA (off by default) ---

// lbmaFeeds: prices.lbma.org.uk/json/<name>.json (as used by the lbma.org.uk
// charts). On 2026-12-09 it returned HTTP 403 (Cloudflare) to non-browser
// clients, so the fetcher is opt-in (LBMA_JSON=1). Licensed data: internal
// storage only, never redistributed. Format (not verified live):
// [{"d":"YYYY-MM-DD","v":[USD, GBP, EUR]}], USD per troy ounce first.
var lbmaFeeds = []struct{ name, instrument, slot string }{
	{"gold_am", "LBMA_XAU", "AM"}, {"gold_pm", "LBMA_XAU", "PM"}, {"silver", "LBMA_XAG", "FIX"},
	{"platinum_am", "LBMA_XPT", "AM"}, {"platinum_pm", "LBMA_XPT", "PM"},
	{"palladium_am", "LBMA_XPD", "AM"}, {"palladium_pm", "LBMA_XPD", "PM"},
}

type lbmaRow struct {
	D string    `json:"d"`
	V []float64 `json:"v"`
}

// decodeLBMA keeps the last keep rows of one feed.
func decodeLBMA(b []byte, instrument, slot string, keep int, f fixingTimes) ([]db.UpsertFixingParams, error) {
	var rs []lbmaRow
	if err := json.Unmarshal(b, &rs); err != nil {
		return nil, fmt.Errorf("decode lbma %s: %w", instrument, err)
	}
	if len(rs) > keep {
		rs = rs[len(rs)-keep:]
	}
	var out []db.UpsertFixingParams
	for _, r := range rs {
		if len(r.V) == 0 || r.V[0] <= 0 {
			continue
		}
		row, err := f.row("LBMA", instrument, slot, r.D, r.V[0], "USD", "ozt")
		if err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, nil
}

func (s *svc) fetchLBMA(ctx context.Context, day time.Time) (bool, error) {
	done := false
	var firstErr error
	for _, fd := range lbmaFeeds {
		resp, b, err := s.get(ctx, http.MethodGet, "https://prices.lbma.org.uk/json/"+fd.name+".json", nil)
		if err == nil && resp.StatusCode != http.StatusOK {
			err = fmt.Errorf("lbma %s status %d", fd.name, resp.StatusCode)
		}
		var rows []db.UpsertFixingParams
		if err == nil {
			rows, err = decodeLBMA(b, fd.instrument, fd.slot, 10, s.fix)
		}
		if err != nil {
			s.log.Error("lbma", "feed", fd.name, "err", err)
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		s.upsertFixings(ctx, "lbma", rows)
		if fd.name == "gold_pm" {
			done = hasDate(rows, day)
		}
	}
	return done, firstErr
}
