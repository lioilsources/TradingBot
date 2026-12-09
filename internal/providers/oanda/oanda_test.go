package oanda

import (
	"math"
	"os"
	"testing"
	"time"
)

func TestDecodeFixture(t *testing.T) {
	f, err := os.Open("testdata/candles.json")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	bars, err := Decode(f, "USDJPY")
	if err != nil {
		t.Fatal(err)
	}
	if len(bars) != 2 { // the incomplete candle is dropped
		t.Fatalf("bars = %d", len(bars))
	}
	b := bars[0]
	if !b.TS.Equal(time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)) || b.BidC != 155.120 || b.AskH != 155.138 ||
		b.NTicks != 42 || math.Abs(b.MidC-155.124) > 1e-9 || math.Abs(b.Spread-0.008) > 1e-9 || b.Provider != Provider {
		t.Fatalf("bar = %+v", b)
	}
}

func TestNewWithoutToken(t *testing.T) {
	if New("", "ua") != nil {
		t.Fatal("client must be nil without token")
	}
}
