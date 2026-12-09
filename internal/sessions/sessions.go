// Package sessions is the market-time library (plan ch. 4, 9): trading
// sessions per venue in local time (DST-correct), holidays, and market-minute
// arithmetic for both 24x5 instruments and session venues.
package sessions

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/lioilsources/TradingBot/internal/config"
)

// Holiday kinds stored in venue_holidays.kind.
const (
	Closed  = "closed"
	Half    = "half"
	NoNight = "no_night"
)

// Clock24x5 is the pseudo-venue in venues.yaml used by instruments with clock 24x5.
const Clock24x5 = "FX24X5"

const dateFmt = "2006-01-02"

// Holiday is one venue_holidays row.
type Holiday struct {
	Venue string
	Date  string // YYYY-MM-DD, venue-local
	Kind  string
	Note  string
}

// Interval is one merged open period [Open, Close).
type Interval struct{ Open, Close time.Time }

// Calendar holds all venues.
type Calendar struct {
	venues map[string]*Venue
}

// Venue is a venue with parsed sessions and holidays.
type Venue struct {
	ID        string
	Loc       *time.Location
	sessions  []session
	halfClose int // minutes after midnight, -1 = none
	holidays  map[string]string
	newYork   *time.Location
}

type session struct {
	name                    string
	days                    [7]bool
	open, close, closeUSStd int
	night, nextTD           bool
}

// Load reads venues.yaml and holidays_override.yaml from dir.
func Load(dir string) (*Calendar, error) {
	vs, err := config.Venues(dir)
	if err != nil {
		return nil, err
	}
	rules, err := config.HolidayOverrides(dir)
	if err != nil {
		return nil, err
	}
	c, err := New(vs)
	if err != nil {
		return nil, err
	}
	hs, err := ExpandRules(rules)
	if err != nil {
		return nil, err
	}
	return c, c.SetHolidays(hs)
}

// New builds a calendar from venue configs (no holidays yet).
func New(vs []config.Venue) (*Calendar, error) {
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		return nil, fmt.Errorf("load America/New_York: %w", err)
	}
	c := &Calendar{venues: map[string]*Venue{}}
	for _, cv := range vs {
		v, err := newVenue(cv, ny)
		if err != nil {
			return nil, fmt.Errorf("venue %s: %w", cv.ID, err)
		}
		if _, dup := c.venues[v.ID]; dup {
			return nil, fmt.Errorf("venue %s: duplicate", v.ID)
		}
		c.venues[v.ID] = v
	}
	return c, nil
}

func newVenue(cv config.Venue, ny *time.Location) (*Venue, error) {
	loc, err := time.LoadLocation(cv.TZ)
	if err != nil {
		return nil, fmt.Errorf("tz %q: %w", cv.TZ, err)
	}
	v := &Venue{ID: cv.ID, Loc: loc, halfClose: -1, holidays: map[string]string{}, newYork: ny}
	if cv.HalfClose != "" {
		if v.halfClose, err = parseHM(cv.HalfClose); err != nil {
			return nil, err
		}
	}
	for _, cs := range cv.Sessions {
		s := session{name: cs.Name, night: cs.Night, closeUSStd: -1}
		switch cs.TradeDate {
		case "", "open":
		case "next":
			s.nextTD = true
		default:
			return nil, fmt.Errorf("session %s: trade_date %q", cs.Name, cs.TradeDate)
		}
		if len(cs.Days) == 0 {
			return nil, fmt.Errorf("session %s: no days", cs.Name)
		}
		for _, d := range cs.Days {
			if d < 0 || d > 6 {
				return nil, fmt.Errorf("session %s: day %d", cs.Name, d)
			}
			s.days[d] = true
		}
		if s.open, err = parseHM(cs.Open); err != nil {
			return nil, err
		}
		if s.close, err = parseHM(cs.Close); err != nil {
			return nil, err
		}
		if cs.CloseUSStd != "" {
			if s.closeUSStd, err = parseHM(cs.CloseUSStd); err != nil {
				return nil, err
			}
		}
		v.sessions = append(v.sessions, s)
	}
	return v, nil
}

func parseHM(s string) (int, error) {
	t, err := time.Parse("15:04", s)
	if err != nil {
		return 0, fmt.Errorf("time %q: %w", s, err)
	}
	return t.Hour()*60 + t.Minute(), nil
}

// ExpandRules turns override rules into per-venue, per-date holidays.
func ExpandRules(rules []config.HolidayRule) ([]Holiday, error) {
	var out []Holiday
	for _, r := range rules {
		if !validKind(r.Kind) {
			return nil, fmt.Errorf("holiday %q: kind %q", r.Note, r.Kind)
		}
		for _, spec := range r.Dates {
			a, b, _ := strings.Cut(spec, "..")
			if b == "" {
				b = a
			}
			from, err := time.Parse(dateFmt, strings.TrimSpace(a))
			if err != nil {
				return nil, fmt.Errorf("holiday date %q: %w", spec, err)
			}
			to, err := time.Parse(dateFmt, strings.TrimSpace(b))
			if err != nil {
				return nil, fmt.Errorf("holiday date %q: %w", spec, err)
			}
			if to.Before(from) {
				return nil, fmt.Errorf("holiday range %q is reversed", spec)
			}
			for d := from; !d.After(to); d = d.AddDate(0, 0, 1) {
				for _, v := range r.Venues {
					out = append(out, Holiday{Venue: v, Date: d.Format(dateFmt), Kind: r.Kind, Note: r.Note})
				}
			}
		}
	}
	return out, nil
}

func validKind(k string) bool { return k == Closed || k == Half || k == NoNight }

// SetHolidays adds holidays; later rows overwrite earlier ones for the same
// venue and date, so apply library rows first and overrides last.
func (c *Calendar) SetHolidays(hs []Holiday) error {
	for _, h := range hs {
		v, err := c.Venue(h.Venue)
		if err != nil {
			return err
		}
		if !validKind(h.Kind) {
			return fmt.Errorf("holiday %s %s: kind %q", h.Venue, h.Date, h.Kind)
		}
		v.holidays[h.Date] = h.Kind
	}
	return nil
}

// Venue returns a venue by id.
func (c *Calendar) Venue(id string) (*Venue, error) {
	v, ok := c.venues[id]
	if !ok {
		return nil, fmt.Errorf("unknown venue %q", id)
	}
	return v, nil
}

// ForInstrument returns the market clock of an instrument: the 24x5
// pseudo-venue or the instrument's session venue.
func (c *Calendar) ForInstrument(in config.Instrument) (*Venue, error) {
	switch in.Clock {
	case "24x5":
		return c.Venue(Clock24x5)
	case "session":
		return c.Venue(in.Venue)
	}
	return nil, fmt.Errorf("instrument %s: clock %q", in.ID, in.Clock)
}

// IsOpen reports whether venue id is open at t.
func (c *Calendar) IsOpen(id string, t time.Time) (bool, error) {
	v, err := c.Venue(id)
	if err != nil {
		return false, err
	}
	return v.IsOpen(t), nil
}

// margin covers the longest merged run of sessions (24x5: < 6 days) so that
// interval boundaries near the query window are real, not window artefacts.
const margin = 8 * 24 * time.Hour

// searchSpan bounds NextOpen/PrevClose; longer closures than this are errors.
const searchSpan = 40 * 24 * time.Hour

// ErrNoSession is returned when no session exists within the search span.
var ErrNoSession = errors.New("sessions: no session within search span")

// Intervals returns merged open intervals intersecting [from, to].
func (v *Venue) Intervals(from, to time.Time) []Interval {
	all := v.raw(from.Add(-margin), to.Add(margin))
	out := all[:0]
	for _, iv := range all {
		if iv.Close.After(from) && !iv.Open.After(to) {
			out = append(out, iv)
		}
	}
	return out
}

// raw generates sessions opening on local dates covering [from, to], merged.
func (v *Venue) raw(from, to time.Time) []Interval {
	lf, lt := from.In(v.Loc), to.In(v.Loc)
	d := time.Date(lf.Year(), lf.Month(), lf.Day()-1, 0, 0, 0, 0, time.UTC)
	end := time.Date(lt.Year(), lt.Month(), lt.Day(), 0, 0, 0, 0, time.UTC)
	var ivs []Interval
	for ; !d.After(end); d = d.AddDate(0, 0, 1) {
		for _, s := range v.sessions {
			if iv, ok := v.session(s, d); ok {
				ivs = append(ivs, iv)
			}
		}
	}
	sort.Slice(ivs, func(i, j int) bool { return ivs[i].Open.Before(ivs[j].Open) })
	var out []Interval
	for _, iv := range ivs {
		if n := len(out); n > 0 && !iv.Open.After(out[n-1].Close) {
			if iv.Close.After(out[n-1].Close) {
				out[n-1].Close = iv.Close
			}
			continue
		}
		out = append(out, iv)
	}
	return out
}

// session builds session s opening on local civil date d (d is UTC midnight).
func (v *Venue) session(s session, d time.Time) (Interval, bool) {
	if !s.days[d.Weekday()] {
		return Interval{}, false
	}
	td := d
	if s.nextTD {
		td = nextWeekday(d)
	}
	kOpen, kTD := v.holidays[d.Format(dateFmt)], v.holidays[td.Format(dateFmt)]
	if kTD == Closed {
		return Interval{}, false
	}
	if s.night && (kOpen == Closed || kOpen == NoNight || (kOpen == Half && v.halfClose < 0)) {
		return Interval{}, false
	}
	closeMin := s.close
	if s.closeUSStd >= 0 && !v.usDST(d) {
		closeMin = s.closeUSStd
	}
	cd := d
	if closeMin <= s.open {
		cd = d.AddDate(0, 0, 1)
	}
	iv := Interval{Open: v.at(d, s.open), Close: v.at(cd, closeMin)}
	if kTD == Half && v.halfClose >= 0 {
		if hc := v.at(td, v.halfClose); iv.Close.After(hc) {
			iv.Close = hc
		}
	}
	return iv, iv.Open.Before(iv.Close)
}

func (v *Venue) at(d time.Time, min int) time.Time {
	return time.Date(d.Year(), d.Month(), d.Day(), min/60, min%60, 0, 0, v.Loc)
}

func (v *Venue) usDST(d time.Time) bool {
	return time.Date(d.Year(), d.Month(), d.Day(), 12, 0, 0, 0, v.newYork).IsDST()
}

func nextWeekday(d time.Time) time.Time {
	d = d.AddDate(0, 0, 1)
	for d.Weekday() == time.Saturday || d.Weekday() == time.Sunday {
		d = d.AddDate(0, 0, 1)
	}
	return d
}

// IsOpen reports whether the venue is in session at t.
func (v *Venue) IsOpen(t time.Time) bool {
	for _, iv := range v.Intervals(t, t) {
		if !t.Before(iv.Open) && t.Before(iv.Close) {
			return true
		}
	}
	return false
}

// NextOpen returns the first session opening at or after t. Inside a session
// this is the opening of the following one.
func (v *Venue) NextOpen(t time.Time) (time.Time, error) {
	for _, iv := range v.Intervals(t, t.Add(searchSpan)) {
		if !iv.Open.Before(t) {
			return iv.Open, nil
		}
	}
	return time.Time{}, fmt.Errorf("%s next open after %s: %w", v.ID, t, ErrNoSession)
}

// PrevClose returns the last session close at or before t.
func (v *Venue) PrevClose(t time.Time) (time.Time, error) {
	ivs := v.Intervals(t.Add(-searchSpan), t)
	for i := len(ivs) - 1; i >= 0; i-- {
		if !ivs[i].Close.After(t) {
			return ivs[i].Close, nil
		}
	}
	return time.Time{}, fmt.Errorf("%s prev close before %s: %w", v.ID, t, ErrNoSession)
}

// MarketTimeBetween is the in-session time between a and b (negative if b < a).
func (v *Venue) MarketTimeBetween(a, b time.Time) time.Duration {
	if b.Before(a) {
		return -v.MarketTimeBetween(b, a)
	}
	var sum time.Duration
	for _, iv := range v.Intervals(a, b) {
		lo, hi := maxT(iv.Open, a), minT(iv.Close, b)
		if hi.After(lo) {
			sum += hi.Sub(lo)
		}
	}
	return sum
}

// MarketMinutesBetween is MarketTimeBetween in minutes.
func (v *Venue) MarketMinutesBetween(a, b time.Time) float64 {
	return v.MarketTimeBetween(a, b).Minutes()
}

// AddMarketMinutes moves t by n in-session minutes (backwards for n < 0).
// From a closed t, counting starts at the next open (previous close for n < 0);
// n == 0 returns t when open, else the next open.
func (v *Venue) AddMarketMinutes(t time.Time, n int) (time.Time, error) {
	if n == 0 {
		if v.IsOpen(t) {
			return t, nil
		}
		return v.NextOpen(t)
	}
	rem := time.Duration(abs(n)) * time.Minute
	const step = 30 * 24 * time.Hour
	cur := t
	for empty := 0; empty < 13; { // ~1 year without a session
		if n > 0 {
			ivs := v.Intervals(cur, cur.Add(step))
			found := false
			for _, iv := range ivs {
				if !iv.Close.After(cur) {
					continue
				}
				found = true
				start := maxT(iv.Open, cur)
				if avail := iv.Close.Sub(start); rem <= avail {
					return start.Add(rem), nil
				} else {
					rem -= avail
				}
				cur = iv.Close
			}
			if !found {
				empty++
				cur = cur.Add(step)
			}
			continue
		}
		ivs := v.Intervals(cur.Add(-step), cur)
		found := false
		for i := len(ivs) - 1; i >= 0; i-- {
			iv := ivs[i]
			if !iv.Open.Before(cur) {
				continue
			}
			found = true
			end := minT(iv.Close, cur)
			if avail := end.Sub(iv.Open); rem <= avail {
				return end.Add(-rem), nil
			} else {
				rem -= avail
			}
			cur = iv.Open
		}
		if !found {
			empty++
			cur = cur.Add(-step)
		}
	}
	return time.Time{}, fmt.Errorf("%s add %d minutes from %s: %w", v.ID, n, t, ErrNoSession)
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

func maxT(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

func minT(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}
