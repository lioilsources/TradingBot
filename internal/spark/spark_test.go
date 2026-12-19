package spark

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestEnsureBatchSubmitsOnlyWhenIdle(t *testing.T) {
	var active []Job
	var got []submitReq
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok" {
			http.Error(w, "auth", http.StatusUnauthorized)
			return
		}
		switch r.Method {
		case http.MethodGet:
			if r.URL.Query().Get("project") != Project {
				t.Errorf("project = %q", r.URL.Query().Get("project"))
			}
			_ = json.NewEncoder(w).Encode(active)
		case http.MethodPost:
			var s submitReq
			_ = json.NewDecoder(r.Body).Decode(&s)
			got = append(got, s)
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(Job{ID: "1219-1", State: "queued"})
		}
	}))
	defer srv.Close()
	c := &Broker{URL: srv.URL, Token: "tok"}
	b := Batch{Dir: "~/Code/TradingBot", Service: "tts", Priority: 10, EstimateMin: 30, MaxMinutes: 50}

	active = []Job{{ID: "old", State: "done"}}
	j, ok, err := c.EnsureBatch(context.Background(), b, "x")
	if err != nil || !ok || j.ID != "1219-1" || len(got) != 1 {
		t.Fatalf("first: j=%v ok=%v err=%v got=%d", j, ok, err, len(got))
	}
	s := got[0]
	if s.Project != Project || !s.Resume || s.Notify || s.Stages[0].Mode != "run" || s.Stages[0].Services[0] != "tts" {
		t.Fatalf("submit = %+v", s)
	}
	if !strings.Contains(s.Stages[0].Command, "critic.worker --drain --max-minutes 50") {
		t.Fatalf("command = %q", s.Stages[0].Command)
	}

	active = []Job{{ID: "1219-1", State: "running"}}
	if _, ok, err := c.EnsureBatch(context.Background(), b, "x"); err != nil || ok || len(got) != 1 {
		t.Fatalf("second: ok=%v err=%v got=%d", ok, err, len(got))
	}
}

func TestBrokerErrorStatus(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "neznámá služba", http.StatusBadRequest)
	}))
	defer srv.Close()
	_, err := (&Broker{URL: srv.URL}).Submit(context.Background(), Batch{Service: "x"}, "t")
	if err == nil || !strings.Contains(err.Error(), "400") {
		t.Fatalf("err = %v", err)
	}
}
