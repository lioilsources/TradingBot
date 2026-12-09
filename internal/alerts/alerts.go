// Package alerts evaluates operational alert rules (plan ch. 18) and sends
// them to a webhook. Rules are pure; Notifier keeps repeat state.
package alerts

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"time"
)

// Alert is one firing condition; Key identifies it for repeat suppression.
type Alert struct {
	Key  string
	Text string
}

// Heartbeat is the last heartbeat of a host.
type Heartbeat struct {
	Host string
	Ts   time.Time
}

// Feed is the health of one source.
type Feed struct {
	Name          string
	PollIntervalS int
	LastOK        *time.Time
}

// Price is the latest live bar of an instrument.
type Price struct {
	Instrument string
	Provider   string
	LastTs     time.Time
	MarketOpen bool // open for the whole gap window
}

// Inputs is everything the rules look at.
type Inputs struct {
	Now              time.Time
	Heartbeats       []Heartbeat
	ExpectedHosts    []string
	Feeds            []Feed
	OldestQueued     *time.Time // oldest queued job of a kind with nothing running
	OldestQueuedKind string
	Prices           []Price
	StartedAt        time.Time // grace period after orchestrator start
}

// Evaluate returns the firing alerts.
func Evaluate(in Inputs) []Alert {
	var out []Alert
	seen := map[string]time.Time{}
	for _, h := range in.Heartbeats {
		seen[h.Host] = h.Ts
	}
	for _, host := range in.ExpectedHosts {
		ts, ok := seen[host]
		if !ok || in.Now.Sub(ts) > 10*time.Minute {
			last := "nikdy"
			if ok {
				last = ts.Format(time.RFC3339)
			}
			out = append(out, Alert{"heartbeat:" + host, fmt.Sprintf("Heartbeat %s chybí > 10 min (poslední: %s)", host, last)})
		}
	}
	warm := in.Now.Sub(in.StartedAt) > 15*time.Minute
	for _, f := range in.Feeds {
		limit := 3 * time.Duration(f.PollIntervalS) * time.Second
		if limit < 3*time.Minute {
			limit = 3 * time.Minute
		}
		if f.LastOK == nil {
			if warm {
				out = append(out, Alert{"feed:" + f.Name, fmt.Sprintf("Feed %s zatím ani jednou neprošel", f.Name)})
			}
			continue
		}
		if in.Now.Sub(*f.LastOK) > limit {
			out = append(out, Alert{"feed:" + f.Name, fmt.Sprintf("Feed %s mlčí od %s", f.Name, f.LastOK.Format(time.RFC3339))})
		}
	}
	if in.OldestQueued != nil && in.Now.Sub(*in.OldestQueued) > 10*time.Minute {
		out = append(out, Alert{"queue", fmt.Sprintf("Fronta: %s čeká od %s a nikdo ho nebere", in.OldestQueuedKind, in.OldestQueued.Format(time.RFC3339))})
	}
	for _, p := range in.Prices {
		if p.MarketOpen && in.Now.Sub(p.LastTs) > 5*time.Minute {
			out = append(out, Alert{"price:" + p.Instrument + ":" + p.Provider, fmt.Sprintf("Díra v cenách %s (%s) od %s", p.Instrument, p.Provider, p.LastTs.Format(time.RFC3339))})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
}

// Notifier sends new alerts, repeats after Repeat and reports recoveries.
type Notifier struct {
	URL    string
	Repeat time.Duration
	Client *http.Client
	sent   map[string]time.Time
}

// Filter returns messages to send now and updates state.
func (n *Notifier) Filter(now time.Time, firing []Alert) []string {
	if n.sent == nil {
		n.sent = map[string]time.Time{}
	}
	var msgs []string
	active := map[string]bool{}
	for _, a := range firing {
		active[a.Key] = true
		if last, ok := n.sent[a.Key]; !ok || now.Sub(last) >= n.Repeat {
			msgs = append(msgs, "⚠️ "+a.Text)
			n.sent[a.Key] = now
		}
	}
	for k := range n.sent {
		if !active[k] {
			msgs = append(msgs, "✅ OK: "+k)
			delete(n.sent, k)
		}
	}
	return msgs
}

// Send posts {"text": msg} to the webhook; without URL it does nothing.
func (n *Notifier) Send(ctx context.Context, msg string) error {
	if n.URL == "" {
		return nil
	}
	b, _ := json.Marshal(map[string]string{"text": "[TradingBot] " + msg, "source": "tradingbot"})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, n.URL, bytes.NewReader(b))
	if err != nil {
		return fmt.Errorf("alert request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	c := n.Client
	if c == nil {
		c = &http.Client{Timeout: 10 * time.Second}
	}
	resp, err := c.Do(req)
	if err != nil {
		return fmt.Errorf("alert send: %w", err)
	}
	resp.Body.Close()
	if resp.StatusCode >= 300 {
		return fmt.Errorf("alert send: status %d", resp.StatusCode)
	}
	return nil
}
