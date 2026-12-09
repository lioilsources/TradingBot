package main

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/lioilsources/TradingBot/internal/config"
	"github.com/lioilsources/TradingBot/internal/sessions"
	"github.com/lioilsources/TradingBot/internal/store/db"
)

// syncConfig writes venues.yaml into venues + venue_sessions and
// holidays_override.yaml into venue_holidays, in one transaction.
func (s *svc) syncConfig(ctx context.Context) error {
	vs, err := config.Venues(s.env.ConfigDir)
	if err != nil {
		return err
	}
	rules, err := config.HolidayOverrides(s.env.ConfigDir)
	if err != nil {
		return err
	}
	hs, err := sessions.ExpandRules(rules)
	if err != nil {
		return err
	}
	rows, err := sessionRows(vs)
	if err != nil {
		return err
	}
	hrows, err := holidayRows(hs)
	if err != nil {
		return err
	}
	err = pgx.BeginFunc(ctx, s.st.Pool, func(tx pgx.Tx) error {
		q := s.st.Q.WithTx(tx)
		for _, v := range vs {
			if err := q.UpsertVenue(ctx, db.UpsertVenueParams{ID: v.ID, Tz: v.TZ, Kind: v.Kind}); err != nil {
				return fmt.Errorf("upsert venue %s: %w", v.ID, err)
			}
			if err := q.DeleteVenueSessions(ctx, v.ID); err != nil {
				return fmt.Errorf("delete sessions %s: %w", v.ID, err)
			}
		}
		for _, r := range rows {
			if err := q.InsertVenueSession(ctx, r); err != nil {
				return fmt.Errorf("insert session %s/%s: %w", r.Venue, r.Name, err)
			}
		}
		for _, h := range hrows {
			if err := q.UpsertVenueHoliday(ctx, h); err != nil {
				return fmt.Errorf("upsert holiday %s: %w", h.Venue, err)
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	s.log.Info("config synced", "venues", len(vs), "sessions", len(rows), "holidays", len(hrows))
	return nil
}

// sessionRows expands sessions to one row per opening weekday.
func sessionRows(vs []config.Venue) ([]db.InsertVenueSessionParams, error) {
	var out []db.InsertVenueSessionParams
	for _, v := range vs {
		for _, se := range v.Sessions {
			o, err := pgTime(se.Open)
			if err != nil {
				return nil, fmt.Errorf("venue %s: %w", v.ID, err)
			}
			c, err := pgTime(se.Close)
			if err != nil {
				return nil, fmt.Errorf("venue %s: %w", v.ID, err)
			}
			for _, d := range se.Days {
				out = append(out, db.InsertVenueSessionParams{Venue: v.ID, Dow: int32(d), OpenLocal: o, CloseLocal: c, Name: se.Name})
			}
		}
	}
	return out, nil
}

func holidayRows(hs []sessions.Holiday) ([]db.UpsertVenueHolidayParams, error) {
	out := make([]db.UpsertVenueHolidayParams, 0, len(hs))
	for _, h := range hs {
		d, err := pgDate(h.Date)
		if err != nil {
			return nil, err
		}
		out = append(out, db.UpsertVenueHolidayParams{Venue: h.Venue, Date: d, Kind: h.Kind, Note: h.Note})
	}
	return out, nil
}

func pgTime(hm string) (pgtype.Time, error) {
	t, err := time.Parse("15:04", hm)
	if err != nil {
		return pgtype.Time{}, fmt.Errorf("time %q: %w", hm, err)
	}
	return pgtype.Time{Microseconds: int64(t.Hour()*3600+t.Minute()*60) * 1e6, Valid: true}, nil
}

func pgDate(s string) (pgtype.Date, error) {
	t, err := time.Parse("2006-01-02", s)
	if err != nil {
		return pgtype.Date{}, fmt.Errorf("date %q: %w", s, err)
	}
	return pgtype.Date{Time: t, Valid: true}, nil
}
