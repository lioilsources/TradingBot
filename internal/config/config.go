// Package config loads env settings and the YAML files in config/.
package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"

	"gopkg.in/yaml.v3"
)

// Env holds process settings from the environment (.env on JODA).
type Env struct {
	DatabaseURL    string // DATABASE_URL
	ConfigDir      string // TB_CONFIG_DIR, default ./config
	APIAddr        string // API_ADDR, default :8110
	AdminToken     string // ADMIN_TOKEN
	WorkerToken    string // WORKER_TOKEN
	OandaToken     string // OANDA_TOKEN (practice only)
	OandaAccount   string // OANDA_ACCOUNT
	GoldAPIKey     string // GOLDAPI_KEY (optional, history only)
	FinnhubKey     string // FINNHUB_KEY (optional)
	AlertURL       string // ALERT_WEBHOOK_URL, generic {"text","source"} webhook
	TelegramToken  string // TELEGRAM_BOT_TOKEN, own alert bot (preferred over the webhook)
	TelegramChatID string // TELEGRAM_CHAT_ID
	AkshareURL     string // AKSHARE_URL, sidecar base URL
	UserAgent      string // TB_USER_AGENT
}

// LoadEnv reads the environment; DATABASE_URL is required.
func LoadEnv() (Env, error) {
	e := Env{
		DatabaseURL:    os.Getenv("DATABASE_URL"),
		ConfigDir:      getenv("TB_CONFIG_DIR", "config"),
		APIAddr:        getenv("API_ADDR", ":8110"),
		AdminToken:     os.Getenv("ADMIN_TOKEN"),
		WorkerToken:    os.Getenv("WORKER_TOKEN"),
		OandaToken:     os.Getenv("OANDA_TOKEN"),
		OandaAccount:   os.Getenv("OANDA_ACCOUNT"),
		GoldAPIKey:     os.Getenv("GOLDAPI_KEY"),
		FinnhubKey:     os.Getenv("FINNHUB_KEY"),
		AlertURL:       os.Getenv("ALERT_WEBHOOK_URL"),
		TelegramToken:  os.Getenv("TELEGRAM_BOT_TOKEN"),
		TelegramChatID: os.Getenv("TELEGRAM_CHAT_ID"),
		AkshareURL:     getenv("AKSHARE_URL", "http://akshare-sidecar:8111"),
		UserAgent:      getenv("TB_USER_AGENT", "tradingbot-research/0.1"),
	}
	if e.DatabaseURL == "" {
		return e, fmt.Errorf("DATABASE_URL is not set")
	}
	return e, nil
}

func getenv(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

// GetenvInt reads an int env var with a default.
func GetenvInt(k string, def int) int {
	if v, err := strconv.Atoi(os.Getenv(k)); err == nil {
		return v
	}
	return def
}

// Instrument is one row of config/instruments.yaml.
type Instrument struct {
	ID          string            `yaml:"id"`
	Description string            `yaml:"description"`
	Up          string            `yaml:"up"`
	Kind        string            `yaml:"kind"`  // fx|metal|fixing|derived
	Clock       string            `yaml:"clock"` // 24x5|session
	Venue       string            `yaml:"venue,omitempty"`
	Providers   map[string]string `yaml:"providers"` // provider -> provider symbol
	PointValue  float64           `yaml:"point_value,omitempty"`
	// Coverage is the F0 acceptance measure: "minute" (default, ≥ 99 % of open
	// minutes) or "hourly" (≥ 99 % of open hours with a bar; sparse Pt/Pd).
	Coverage string `yaml:"coverage,omitempty"`
}

// Venue is one row of config/venues.yaml. Times are local HH:MM.
type Venue struct {
	ID       string    `yaml:"id"`
	TZ       string    `yaml:"tz"`
	Kind     string    `yaml:"kind"` // fx_session|exchange|benchmark|onshore
	Sessions []Session `yaml:"sessions"`
	Fixings  []Fixing  `yaml:"fixings"`
	Verify   string    `yaml:"verify,omitempty"` // open OVĚŘIT note
	Calendar string    `yaml:"exchange_calendar,omitempty"`
	// HalfClose is the local close on `half` holiday days; empty means a half
	// day only drops night sessions.
	HalfClose string `yaml:"half_close,omitempty"`
}

// Session is a trading window; Days uses 0=Sunday … 6=Saturday (local).
type Session struct {
	Name  string `yaml:"name"`
	Days  []int  `yaml:"days"`
	Open  string `yaml:"open"`
	Close string `yaml:"close"` // <= Open means next local day
	// CloseUSStd replaces Close while America/New_York is on standard time
	// (MCX evening close follows US DST).
	CloseUSStd string `yaml:"close_us_std,omitempty"`
	// Night sessions need their opening day to be a trading day and are
	// dropped on no_night days.
	Night bool `yaml:"night,omitempty"`
	// TradeDate is "open" (default) or "next": the session belongs to the
	// next weekday's trading date (night sessions, CME Globex day).
	TradeDate string `yaml:"trade_date,omitempty"`
}

// Fixing is a benchmark slot.
type Fixing struct {
	Slot       string `yaml:"slot"` // AM|PM|FIX|CLOSE
	Time       string `yaml:"time"`
	Instrument string `yaml:"instrument"`
}

// Source is one row of config/sources.yaml.
type Source struct {
	Name          string `yaml:"name"`
	URL           string `yaml:"url"`
	Kind          string `yaml:"kind"`
	FetchKind     string `yaml:"fetch_kind"` // rss|gdelt|akshare|html
	Country       string `yaml:"country"`
	City          string `yaml:"city"`
	TZ            string `yaml:"tz"`
	Lang          string `yaml:"lang"`
	Tier          string `yaml:"tier"`
	PollIntervalS int    `yaml:"poll_interval_s"`
	Paywalled     bool   `yaml:"paywalled"`
	LicenseNote   string `yaml:"license_note"`
	Enabled       *bool  `yaml:"enabled,omitempty"`
	Verified      string `yaml:"verified,omitempty"` // date the URL was checked
}

// GroupKey is region × lang × kind (plan ch. 6).
func (s Source) GroupKey() string { return s.Country + "|" + s.Lang + "|" + s.Kind }

// IsEnabled defaults to true.
func (s Source) IsEnabled() bool { return s.Enabled == nil || *s.Enabled }

// GdeltQuery is one GDELT DOC 2.0 topic query.
type GdeltQuery struct {
	Name  string `yaml:"name"`
	Query string `yaml:"query"`
	Lang  string `yaml:"lang"`
}

// SourcesFile is config/sources.yaml.
type SourcesFile struct {
	Sources []Source     `yaml:"sources"`
	Gdelt   []GdeltQuery `yaml:"gdelt"`
}

// Load decodes config/<name> into v.
func Load(dir, name string, v any) error {
	b, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		return fmt.Errorf("read %s: %w", name, err)
	}
	if err := yaml.Unmarshal(b, v); err != nil {
		return fmt.Errorf("parse %s: %w", name, err)
	}
	return nil
}

// Instruments loads config/instruments.yaml.
func Instruments(dir string) ([]Instrument, error) {
	var f struct {
		Instruments []Instrument `yaml:"instruments"`
	}
	return f.Instruments, Load(dir, "instruments.yaml", &f)
}

// Venues loads config/venues.yaml.
func Venues(dir string) ([]Venue, error) {
	var f struct {
		Venues []Venue `yaml:"venues"`
	}
	return f.Venues, Load(dir, "venues.yaml", &f)
}

// HolidayRule is one entry of config/holidays_override.yaml. Dates holds
// YYYY-MM-DD values or inclusive ranges "YYYY-MM-DD..YYYY-MM-DD".
type HolidayRule struct {
	Venues []string `yaml:"venues"`
	Kind   string   `yaml:"kind"` // closed|half|no_night
	Dates  []string `yaml:"dates"`
	Note   string   `yaml:"note"`
	Status string   `yaml:"status,omitempty"` // official|provisional|inferred
	Source string   `yaml:"source,omitempty"`
}

// HolidayOverrides loads config/holidays_override.yaml.
func HolidayOverrides(dir string) ([]HolidayRule, error) {
	var f struct {
		Holidays []HolidayRule `yaml:"holidays"`
	}
	return f.Holidays, Load(dir, "holidays_override.yaml", &f)
}

// Sources loads config/sources.yaml.
func Sources(dir string) (SourcesFile, error) {
	var f SourcesFile
	return f, Load(dir, "sources.yaml", &f)
}

// Getenv reads a string env var with a default.
func Getenv(k, def string) string { return getenv(k, def) }
