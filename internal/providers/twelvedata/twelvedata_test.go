package twelvedata

import (
	"os"
	"testing"
	"time"
)

func TestDecodeFixture(t *testing.T) {
	f, err := os.Open("testdata/time_series.json")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	bars, err := Decode(f, "USDJPY")
	if err != nil {
		t.Fatal(err)
	}
	if len(bars) != 2 || bars[1].MidC != 155.12 || !bars[1].TS.Equal(time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)) {
		t.Fatalf("bars = %+v", bars)
	}
}
