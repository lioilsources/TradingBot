package alerts

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)

func TestEvaluate(t *testing.T) {
	old := t0.Add(-11 * time.Minute)
	fresh := t0.Add(-time.Minute)
	got := Evaluate(Inputs{
		Now: t0, StartedAt: t0.Add(-time.Hour),
		Heartbeats:    []Heartbeat{{"nb", old}, {"spark", fresh}},
		ExpectedHosts: []string{"nb", "spark", "ghost"},
		Feeds:         []Feed{{"fed", 60, &old}, {"boj", 60, &fresh}, {"new", 60, nil}},
		OldestQueued:  &old,
		Prices:        []Price{{"XAUUSD", "goldapi", old, true, 0}, {"USDJPY", "oanda", old, false, 0}, {"USDCNH", "twelvedata", old, true, 15 * time.Minute}},
	})
	want := []string{"feed:fed", "feed:new", "heartbeat:ghost", "heartbeat:nb", "price:XAUUSD:goldapi", "queue"}
	if len(got) != len(want) {
		t.Fatalf("got %v", got)
	}
	for i := range want {
		if got[i].Key != want[i] {
			t.Fatalf("got %v", got)
		}
	}
}

func TestNotifierRepeatAndRecovery(t *testing.T) {
	n := &Notifier{Repeat: 2 * time.Hour}
	a := []Alert{{"heartbeat:nb", "x"}}
	if m := n.Filter(t0, a); len(m) != 1 {
		t.Fatal(m)
	}
	if m := n.Filter(t0.Add(time.Hour), a); len(m) != 0 {
		t.Fatal(m)
	}
	if m := n.Filter(t0.Add(2*time.Hour), a); len(m) != 1 {
		t.Fatal(m)
	}
	if m := n.Filter(t0.Add(3*time.Hour), nil); len(m) != 1 || m[0] != "✅ OK: heartbeat:nb" {
		t.Fatal(m)
	}
}

func TestSendTelegramHidesToken(t *testing.T) {
	var got map[string]string
	var path string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		_ = json.NewDecoder(r.Body).Decode(&got)
	}))
	defer srv.Close()
	n := &Notifier{TelegramToken: "TOK", TelegramChatID: "42", TelegramBase: srv.URL, URL: "http://unused.invalid"}
	if err := n.Send(context.Background(), "hi"); err != nil {
		t.Fatal(err)
	}
	if path != "/botTOK/sendMessage" || got["chat_id"] != "42" || got["text"] != "[TradingBot] hi" {
		t.Fatalf("path %q body %v", path, got)
	}
	n.TelegramBase = "http://127.0.0.1:1" // refused, devconv:allow-ip
	err := n.Send(context.Background(), "x")
	if err == nil || strings.Contains(err.Error(), "TOK") {
		t.Fatalf("err %v must exist and not contain the token", err)
	}
}
