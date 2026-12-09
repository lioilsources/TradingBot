package goldapi

import (
	"os"
	"strings"
	"testing"
)

func TestDecodeFixture(t *testing.T) {
	f, err := os.Open("testdata/xag.json")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	q, err := Decode(f)
	if err != nil {
		t.Fatal(err)
	}
	if q.Symbol != "XAG" || q.Currency != "USD" || q.Price < 1 || q.Price > 1000 || q.UpdatedAt.Year() != 2026 {
		t.Fatalf("quote = %+v", q)
	}
}

func TestDecodeNoPrice(t *testing.T) {
	if _, err := Decode(strings.NewReader(`{"error":"x"}`)); err == nil {
		t.Fatal("want error")
	}
}
