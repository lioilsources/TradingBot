// Package feeds holds what the news ingesters share: URL normalisation,
// the published_precision rule (plan ch. 7 step 1), contamination marking
// (plan ch. 15 rule 2), language heuristics and the poll loop.
package feeds

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"golang.org/x/net/html"

	"github.com/lioilsources/TradingBot/internal/clock"
	"github.com/lioilsources/TradingBot/internal/store/db"
)

// Store is the subset of db.Queries the ingesters write to.
type Store interface {
	InsertArticle(ctx context.Context, arg db.InsertArticleParams) (int64, error)
	InsertFeedHealth(ctx context.Context, arg db.InsertFeedHealthParams) error
	SetSourceCacheHeaders(ctx context.Context, arg db.SetSourceCacheHeadersParams) error
}

// Insert stores a and reports whether it was new (false on a known url_hash).
func Insert(ctx context.Context, s Store, a db.InsertArticleParams) (bool, error) {
	if _, err := s.InsertArticle(ctx, a); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return false, nil
		}
		return false, fmt.Errorf("insert article %s: %w", a.Url, err)
	}
	return true, nil
}

// Health writes one feed_health row; latency and error are optional.
func Health(ctx context.Context, s Store, sourceID int64, ts time.Time, nNew int, latency time.Duration, pollErr error) error {
	ms := int32(latency.Milliseconds())
	row := db.InsertFeedHealthParams{SourceID: sourceID, Ts: ts, Ok: pollErr == nil, NNew: int32(nNew), LatencyMs: &ms}
	if pollErr != nil {
		e := pollErr.Error()
		row.Error = &e
	}
	if err := s.InsertFeedHealth(ctx, row); err != nil {
		return fmt.Errorf("feed_health %d: %w", sourceID, err)
	}
	return nil
}

// trackingParams are query keys dropped by NormalizeURL (prefix match for utm_).
var trackingParams = map[string]bool{
	"fbclid": true, "gclid": true, "dclid": true, "msclkid": true, "mc_cid": true, "mc_eid": true,
	"cmpid": true, "ncid": true, "ocid": true, "icid": true, "rss": true, "ref": true, "ref_src": true,
	"src": true, "feed": true, "smid": true, "taid": true, "yptr": true, "guccounter": true,
	"_ga": true, "spm": true, "share": true, "from": true, "module": true, "pgtype": true,
}

// NormalizeURL lowercases scheme and host, drops the fragment, default ports
// and tracking parameters, and sorts the remaining query.
func NormalizeURL(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "", fmt.Errorf("parse url %q: %w", raw, err)
	}
	if u.Scheme == "" || u.Host == "" {
		return "", fmt.Errorf("url %q is not absolute", raw)
	}
	u.Scheme = strings.ToLower(u.Scheme)
	host := strings.ToLower(u.Hostname())
	if p := u.Port(); p != "" && !(p == "80" && u.Scheme == "http") && !(p == "443" && u.Scheme == "https") {
		host += ":" + p
	}
	u.Host = host
	u.Fragment, u.RawFragment = "", ""
	if u.Path == "" {
		u.Path = "/"
	}
	q := u.Query()
	for k := range q {
		lk := strings.ToLower(k)
		if strings.HasPrefix(lk, "utm_") || trackingParams[lk] {
			q.Del(k)
		}
	}
	u.RawQuery = encodeSorted(q)
	return u.String(), nil
}

func encodeSorted(q url.Values) string {
	keys := make([]string, 0, len(q))
	for k := range q {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, k := range keys {
		vs := append([]string(nil), q[k]...)
		sort.Strings(vs)
		for _, v := range vs {
			if b.Len() > 0 {
				b.WriteByte('&')
			}
			b.WriteString(url.QueryEscape(k) + "=" + url.QueryEscape(v))
		}
	}
	return b.String()
}

// Hash is the hex sha256 of s (url_hash, content_hash).
func Hash(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

// Precision values of articles.published_precision.
const (
	PrecSecond  = "s"
	PrecMinute  = "min"
	PrecDate    = "date"
	PrecUnknown = "unknown"
)

var (
	reSeconds = regexp.MustCompile(`\d{1,2}:\d{2}:\d{2}`)
	reMinutes = regexp.MustCompile(`\d{1,2}:\d{2}`)
)

// MaxAge is how old an item may be at first sight before its timestamp is distrusted.
const MaxAge = 24 * time.Hour

// futureSkew tolerates small clock differences between publisher and us.
const futureSkew = time.Minute

// Precision applies plan ch. 7 step 1. raw is the timestamp text as found in
// the feed. Missing, future or > 24 h old at first sight → unknown; date-only
// → date; seconds present → s; otherwise min.
func Precision(pub *time.Time, raw string, firstSeen time.Time) string {
	if pub == nil || pub.IsZero() {
		return PrecUnknown
	}
	if pub.After(firstSeen.Add(futureSkew)) || firstSeen.Sub(*pub) > MaxAge {
		return PrecUnknown
	}
	switch {
	case reSeconds.MatchString(raw):
		return PrecSecond
	case reMinutes.MatchString(raw):
		return PrecMinute
	default:
		return PrecDate
	}
}

// EffectiveTime is the time used for computations: published_at unless the
// precision is unknown, then first_seen_at.
func EffectiveTime(pub *time.Time, prec string, firstSeen time.Time) time.Time {
	if pub == nil || prec == PrecUnknown {
		return firstSeen
	}
	return *pub
}

// Contamination marks articles the analyst LLM may have seen in training.
//
// TODO(plan ch. 15 rule 2): the model cutoff belongs to the run config
// (runs.model_cutoff_date); until the analyst model is fixed, MODEL_CUTOFF_DATE
// in the environment is the hook. Unset means nothing is contaminated.
type Contamination struct {
	limit *time.Time // cutoff + 30 days
}

// ContaminationFromEnv reads MODEL_CUTOFF_DATE (YYYY-MM-DD).
func ContaminationFromEnv() (Contamination, error) {
	v := os.Getenv("MODEL_CUTOFF_DATE")
	if v == "" {
		return Contamination{}, nil
	}
	d, err := time.Parse(time.DateOnly, v)
	if err != nil {
		return Contamination{}, fmt.Errorf("MODEL_CUTOFF_DATE: %w", err)
	}
	return NewContamination(d), nil
}

// NewContamination marks everything effective at or before cutoff + 30 days.
func NewContamination(cutoff time.Time) Contamination {
	l := cutoff.UTC().AddDate(0, 0, 30)
	return Contamination{limit: &l}
}

// Is reports whether an article effective at t is contaminated.
func (c Contamination) Is(t time.Time) bool { return c.limit != nil && !t.After(*c.limit) }

// StripHTML returns the visible text of an HTML fragment with collapsed spaces.
func StripHTML(s string) string {
	if !strings.ContainsAny(s, "<&") {
		return collapse(s)
	}
	z := html.NewTokenizer(strings.NewReader(s))
	var b strings.Builder
	skip := 0
	for {
		switch z.Next() {
		case html.ErrorToken:
			return collapse(b.String())
		case html.TextToken:
			if skip == 0 {
				b.Write(z.Text())
			}
		case html.StartTagToken:
			if n, _ := z.TagName(); string(n) == "script" || string(n) == "style" {
				skip++
			}
			b.WriteByte(' ')
		case html.EndTagToken:
			if n, _ := z.TagName(); (string(n) == "script" || string(n) == "style") && skip > 0 {
				skip--
			}
			b.WriteByte(' ')
		case html.SelfClosingTagToken:
			b.WriteByte(' ')
		}
	}
}

func collapse(s string) string { return strings.Join(strings.Fields(s), " ") }

// Truncate cuts s to at most n runes.
func Truncate(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n])
}

// DetectLang is a script heuristic: kana → ja, Hangul → ko, mostly Han → zh,
// otherwise fallback (the source language).
func DetectLang(text, fallback string) string {
	var letters, kana, han, hangul int
	for _, r := range Truncate(text, 2000) {
		switch {
		case unicode.In(r, unicode.Hiragana, unicode.Katakana):
			kana++
		case unicode.Is(unicode.Han, r):
			han++
		case unicode.Is(unicode.Hangul, r):
			hangul++
		case !unicode.IsLetter(r):
			continue
		}
		letters++
	}
	if letters == 0 {
		return fallback
	}
	switch {
	case kana*20 >= letters && kana > 0:
		return "ja"
	case hangul*3 >= letters:
		return "ko"
	case han*3 >= letters:
		if fallback == "ja" {
			return "ja" // kanji-only headline from a Japanese source
		}
		return "zh"
	case (kana+han+hangul)*3 < letters && (fallback == "ja" || fallback == "zh" || fallback == "ko"):
		return "en" // Latin text from a CJK source, e.g. an English edition
	}
	return fallback
}

// Loop calls poll every interval ± 10 % until ctx is done. The first call is
// delayed by a random share of the interval so pollers do not start together.
func Loop(ctx context.Context, clk clock.Clock, interval time.Duration, poll func(context.Context)) error {
	if interval <= 0 {
		interval = time.Minute
	}
	if err := clk.Sleep(ctx, time.Duration(rand.Int64N(int64(interval)))); err != nil {
		return err
	}
	for {
		poll(ctx)
		j := time.Duration(rand.Int64N(int64(interval)/5+1)) - interval/10
		if err := clk.Sleep(ctx, interval+j); err != nil {
			return err
		}
	}
}
