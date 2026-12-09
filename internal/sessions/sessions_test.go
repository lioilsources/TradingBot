package sessions

import (
	"errors"
	"testing"
	"time"

	"github.com/lioilsources/TradingBot/internal/config"
)

const cfgDir = "../../config"

func load(t *testing.T) *Calendar {
	t.Helper()
	c, err := Load(cfgDir)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func venue(t *testing.T, c *Calendar, id string) *Venue {
	t.Helper()
	v, err := c.Venue(id)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// ts parses "2006-01-02 15:04" in zone tz.
func ts(t *testing.T, tz, s string) time.Time {
	t.Helper()
	loc, err := time.LoadLocation(tz)
	if err != nil {
		t.Fatal(err)
	}
	v, err := time.ParseInLocation("2006-01-02 15:04", s, loc)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

const (
	utc = "UTC"
	sha = "Asia/Shanghai"
	tyo = "Asia/Tokyo"
	nyc = "America/New_York"
	ist = "Asia/Kolkata"
)

func TestIsOpen(t *testing.T) {
	c := load(t)
	cases := []struct {
		name, venue, tz, at string
		want                bool
	}{
		// 24x5: Sun 17:00 – Fri 17:00 New York.
		{"24x5 fri before close winter", Clock24x5, utc, "2026-12-11 21:59", true},
		{"24x5 fri close winter 22:00 UTC", Clock24x5, utc, "2026-12-11 22:00", false},
		{"24x5 saturday", Clock24x5, utc, "2026-12-12 12:00", false},
		{"24x5 sun before open", Clock24x5, utc, "2026-12-13 21:59", false},
		{"24x5 sun open winter", Clock24x5, utc, "2026-12-13 22:00", true},
		{"24x5 wed midnight", Clock24x5, utc, "2026-12-09 00:00", true},
		{"24x5 fri close summer 21:00 UTC", Clock24x5, utc, "2026-07-10 21:00", false},
		{"24x5 fri summer 20:59", Clock24x5, utc, "2026-07-10 20:59", true},
		{"24x5 sun after US spring forward", Clock24x5, utc, "2026-03-08 21:00", true},
		{"24x5 sun after US fall back closed 21:00", Clock24x5, utc, "2026-11-01 21:00", false},
		{"24x5 sun after US fall back open 22:00", Clock24x5, utc, "2026-11-01 22:00", true},

		// UK DST: 08:00 London = 08:00 UTC (GMT) / 07:00 UTC (BST).
		{"london fri GMT 07:30 UTC", "FX_LONDON", utc, "2026-03-27 07:30", false},
		{"london mon BST 07:30 UTC", "FX_LONDON", utc, "2026-03-30 07:30", true},
		{"london fri BST 07:30 UTC", "FX_LONDON", utc, "2026-10-23 07:30", true},
		{"london mon GMT 07:30 UTC", "FX_LONDON", utc, "2026-10-26 07:30", false},

		// COMEX: Sun–Fri 18:00–17:00 ET, break 17:00–18:00.
		{"comex sun open after DST", "COMEX", utc, "2026-03-08 22:00", true},
		{"comex sun before open", "COMEX", utc, "2026-03-08 21:59", false},
		{"comex daily break", "COMEX", nyc, "2026-03-10 17:30", false},
		{"comex overnight", "COMEX", nyc, "2026-03-10 23:00", true},
		{"comex fri after close", "COMEX", nyc, "2026-03-13 17:00", false},

		// SGE: day 09:00–15:30 (no lunch break since 2019), night 20:00–02:30.
		{"sge night after midnight", "SGE", sha, "2026-12-08 01:00", true},
		{"sge night end", "SGE", sha, "2026-12-08 02:30", false},
		{"sge noon continuous", "SGE", sha, "2026-12-08 12:00", true},
		{"sge after day close", "SGE", sha, "2026-12-08 15:30", false},
		{"sge night open", "SGE", sha, "2026-12-08 20:00", true},
		{"sge friday night into saturday", "SGE", sha, "2026-12-12 02:00", true},
		{"sge no sunday night", "SGE", sha, "2026-12-14 01:00", false},
		{"sge no_night before mid-autumn", "SGE", sha, "2026-09-24 20:30", false},
		{"sge day before mid-autumn", "SGE", sha, "2026-09-24 15:00", true},
		{"sge holiday", "SGE", sha, "2026-09-25 10:00", false},
		{"sge last holiday evening", "SGE", sha, "2026-10-07 20:30", false},
		{"sge reopen day", "SGE", sha, "2026-10-08 10:00", true},
		{"sge reopen night", "SGE", sha, "2026-10-08 20:30", true},
		{"sge 2027 provisional dragon boat eve", "SGE", sha, "2027-06-08 20:30", false},

		// SHFE: 09:00–10:15, 10:30–11:30, 13:30–15:00, night 21:00–02:30.
		{"shfe morning break", "SHFE", sha, "2026-12-09 10:20", false},
		{"shfe lunch break", "SHFE", sha, "2026-12-09 12:00", false},
		{"shfe afternoon", "SHFE", sha, "2026-12-09 13:30", true},
		{"shfe night", "SHFE", sha, "2026-12-09 23:00", true},

		// CFETS: 09:30 – 03:00 next day.
		{"cfets after midnight", "CFETS", sha, "2026-12-09 02:59", true},
		{"cfets close 03:00", "CFETS", sha, "2026-12-09 03:00", false},
		{"cfets before open", "CFETS", sha, "2026-12-09 09:29", false},
		{"cfets open", "CFETS", sha, "2026-12-09 09:30", true},
		{"cfets friday session into saturday", "CFETS", sha, "2026-12-12 02:00", true},
		{"cfets monday early closed", "CFETS", sha, "2026-12-14 02:00", false},
		{"cfets national day", "CFETS", sha, "2026-10-01 10:00", false},
		{"cfets make-up saturday closed", "CFETS", sha, "2026-02-14 10:00", false},

		// OSE holiday trading vs FX Tokyo.
		{"ose trades on coming-of-age day", "OSE", tyo, "2026-01-12 10:00", true},
		{"fx tokyo closed on coming-of-age day", "FX_TOKYO", tyo, "2026-01-12 10:00", false},
		{"ose night before 12-31 dropped", "OSE", tyo, "2026-12-30 18:00", false},
		{"ose night before BCP monday dropped", "OSE", tyo, "2026-11-20 18:00", false},
		{"ose regular night", "OSE", tyo, "2026-11-19 18:00", true},
		{"ose night end", "OSE", tyo, "2026-12-09 06:00", false},

		// MCX close follows US DST.
		{"mcx winter 23:40", "MCX", ist, "2026-12-09 23:40", true},
		{"mcx summer 23:40", "MCX", ist, "2026-07-08 23:40", false},
		{"mcx summer 23:29", "MCX", ist, "2026-07-08 23:29", true},

		{"lbma never open", "LBMA", "Europe/London", "2026-12-09 10:30", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := c.IsOpen(tc.venue, ts(t, tc.tz, tc.at))
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Fatalf("IsOpen(%s, %s %s) = %v, want %v", tc.venue, tc.at, tc.tz, got, tc.want)
			}
		})
	}
}

func TestNextOpenPrevClose(t *testing.T) {
	c := load(t)
	cases := []struct {
		name, venue, tz, at, next, prev string
	}{
		{"24x5 weekend", Clock24x5, utc, "2026-12-12 12:00", "2026-12-13 22:00", "2026-12-11 22:00"},
		{"24x5 across US spring forward", Clock24x5, utc, "2026-03-07 12:00", "2026-03-08 21:00", "2026-03-06 22:00"},
		{"london across UK spring forward", "FX_LONDON", utc, "2026-03-28 12:00", "2026-03-30 07:00", "2026-03-27 17:00"},
		{"london across UK fall back", "FX_LONDON", utc, "2026-10-24 12:00", "2026-10-26 08:00", "2026-10-23 16:00"},
		{"sge spring festival", "SGE", sha, "2026-02-13 16:00", "2026-02-24 09:00", "2026-02-13 15:30"},
		{"sge inside day session", "SGE", sha, "2026-12-09 10:00", "2026-12-09 20:00", "2026-12-09 02:30"},
		{"shfe lunch", "SHFE", sha, "2026-12-09 12:00", "2026-12-09 13:30", "2026-12-09 11:30"},
		{"cfets weekend", "CFETS", sha, "2026-12-13 12:00", "2026-12-14 09:30", "2026-12-12 03:00"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			v := venue(t, c, tc.venue)
			at := ts(t, tc.tz, tc.at)
			n, err := v.NextOpen(at)
			if err != nil {
				t.Fatal(err)
			}
			if want := ts(t, tc.tz, tc.next); !n.Equal(want) {
				t.Errorf("NextOpen = %s, want %s", n.In(want.Location()), want)
			}
			p, err := v.PrevClose(at)
			if err != nil {
				t.Fatal(err)
			}
			if want := ts(t, tc.tz, tc.prev); !p.Equal(want) {
				t.Errorf("PrevClose = %s, want %s", p.In(want.Location()), want)
			}
		})
	}
}

func TestMarketMinutesBetween(t *testing.T) {
	c := load(t)
	cases := []struct {
		name, venue, tz, a, b string
		want                  float64
	}{
		{"24x5 full winter week", Clock24x5, utc, "2026-12-13 00:00", "2026-12-19 00:00", 120 * 60},
		{"24x5 two weeks across US DST", Clock24x5, utc, "2026-03-01 00:00", "2026-03-14 00:00", 2 * 120 * 60},
		// Fri 21:00–22:00 UTC (EST) + Sun 21:00 (EDT) – Mon 00:00 UTC.
		{"24x5 weekend over spring forward", Clock24x5, utc, "2026-03-06 21:00", "2026-03-09 00:00", 60 + 180},
		{"24x5 reversed is negative", Clock24x5, utc, "2026-12-09 01:00", "2026-12-09 00:00", -60},
		{"shfe day with breaks", "SHFE", sha, "2026-12-09 08:00", "2026-12-09 16:00", 75 + 60 + 90},
		{"sge day continuous", "SGE", sha, "2026-12-09 08:00", "2026-12-09 16:00", 390},
		{"sge night over midnight", "SGE", sha, "2026-12-09 19:00", "2026-12-10 08:00", 390},
		{"cfets session over midnight", "CFETS", sha, "2026-12-09 09:00", "2026-12-10 09:00", 17*60 + 30},
		{"sge holiday week", "SGE", sha, "2026-10-01 00:00", "2026-10-08 00:00", 0},
		{"comex day with break", "COMEX", nyc, "2026-03-10 00:00", "2026-03-11 00:00", 23 * 60},
		{"london day across UK DST weekend", "FX_LONDON", utc, "2026-03-27 00:00", "2026-03-31 00:00", 2 * 9 * 60},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := venue(t, c, tc.venue).MarketMinutesBetween(ts(t, tc.tz, tc.a), ts(t, tc.tz, tc.b))
			if got != tc.want {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestAddMarketMinutes(t *testing.T) {
	c := load(t)
	cases := []struct {
		name, venue, tz, at string
		n                   int
		want                string
	}{
		{"24x5 over weekend", Clock24x5, utc, "2026-12-11 21:50", 20, "2026-12-13 22:10"},
		{"24x5 back over weekend", Clock24x5, utc, "2026-12-13 22:10", -20, "2026-12-11 21:50"},
		{"24x5 from closed starts at open", Clock24x5, utc, "2026-12-12 12:00", 5, "2026-12-13 22:05"},
		{"24x5 zero when closed", Clock24x5, utc, "2026-12-12 12:00", 0, "2026-12-13 22:00"},
		{"24x5 zero when open", Clock24x5, utc, "2026-12-09 12:00", 0, "2026-12-09 12:00"},
		{"shfe over morning break", "SHFE", sha, "2026-12-09 10:10", 10, "2026-12-09 10:35"},
		{"shfe over lunch", "SHFE", sha, "2026-12-09 11:20", 20, "2026-12-09 13:40"},
		{"sge day into night", "SGE", sha, "2026-12-09 15:20", 20, "2026-12-09 20:10"},
		{"sge night over midnight", "SGE", sha, "2026-12-09 23:50", 20, "2026-12-10 00:10"},
		{"sge over spring festival", "SGE", sha, "2026-02-13 15:20", 20, "2026-02-24 09:10"},
		{"sge back over spring festival", "SGE", sha, "2026-02-24 09:10", -20, "2026-02-13 15:20"},
		{"cfets over 03:00 close", "CFETS", sha, "2026-12-09 02:50", 20, "2026-12-09 09:40"},
		{"london over UK DST weekend", "FX_LONDON", utc, "2026-03-27 16:50", 20, "2026-03-30 07:10"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := venue(t, c, tc.venue).AddMarketMinutes(ts(t, tc.tz, tc.at), tc.n)
			if err != nil {
				t.Fatal(err)
			}
			if want := ts(t, tc.tz, tc.want); !got.Equal(want) {
				t.Fatalf("got %s, want %s", got.In(want.Location()), want)
			}
		})
	}
}

func TestHalfAndClosedTradeDate(t *testing.T) {
	c := load(t)
	err := c.SetHolidays([]Holiday{
		{Venue: "COMEX", Date: "2026-11-27", Kind: Half},
		{Venue: "COMEX", Date: "2027-01-18", Kind: Closed},
	})
	if err != nil {
		t.Fatal(err)
	}
	v := venue(t, c, "COMEX")
	for _, tc := range []struct {
		at   string
		want bool
	}{
		{"2026-11-27 13:29", true},
		{"2026-11-27 13:31", false},
		{"2027-01-17 19:00", false}, // Sunday session belongs to closed Monday
		{"2027-01-18 19:00", true},  // Monday evening belongs to Tuesday
	} {
		if got := v.IsOpen(ts(t, nyc, tc.at)); got != tc.want {
			t.Errorf("COMEX %s: got %v want %v", tc.at, got, tc.want)
		}
	}
}

func TestExpandRules(t *testing.T) {
	hs, err := ExpandRules([]config.HolidayRule{{Venues: []string{"A", "B"}, Kind: Closed, Dates: []string{"2026-02-27..2026-03-02", "2026-05-01"}}})
	if err != nil {
		t.Fatal(err)
	}
	if len(hs) != 10 || hs[0].Date != "2026-02-27" || hs[7].Date != "2026-03-02" || hs[9].Venue != "B" {
		t.Fatalf("unexpected expansion: %+v", hs)
	}
	for _, bad := range []config.HolidayRule{
		{Venues: []string{"A"}, Kind: "weird", Dates: []string{"2026-01-01"}},
		{Venues: []string{"A"}, Kind: Closed, Dates: []string{"2026-01-05..2026-01-01"}},
		{Venues: []string{"A"}, Kind: Closed, Dates: []string{"2026-13-01"}},
	} {
		if _, err := ExpandRules([]config.HolidayRule{bad}); err == nil {
			t.Errorf("expected error for %+v", bad)
		}
	}
}

func TestLoadConfig(t *testing.T) {
	c := load(t)
	for _, id := range []string{Clock24x5, "FX_TOKYO", "FX_LONDON", "FX_NEWYORK", "CFETS", "LBMA", "COMEX", "SGE", "SHFE", "OSE", "MCX"} {
		venue(t, c, id)
	}
	if err := c.SetHolidays([]Holiday{{Venue: "NOPE", Date: "2026-01-01", Kind: Closed}}); err == nil {
		t.Error("unknown venue accepted")
	}
	ins, err := config.Instruments(cfgDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, in := range ins {
		if in.Kind == "derived" {
			continue
		}
		v, err := c.ForInstrument(in)
		if err != nil {
			t.Fatalf("instrument %s: %v", in.ID, err)
		}
		if in.Clock == "24x5" && v.ID != Clock24x5 {
			t.Errorf("instrument %s: clock venue %s", in.ID, v.ID)
		}
	}
	if _, err := venue(t, c, "LBMA").NextOpen(ts(t, utc, "2026-12-09 00:00")); !errors.Is(err, ErrNoSession) {
		t.Errorf("LBMA NextOpen err = %v", err)
	}
}
