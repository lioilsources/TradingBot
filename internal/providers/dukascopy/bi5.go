// Package dukascopy downloads and parses the free Dukascopy tick datafeed
// (hourly LZMA-compressed .bi5 files) and aggregates ticks into 1m bars.
package dukascopy

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"math"
	"time"

	"github.com/ulikunitz/xz/lzma"

	"github.com/lioilsources/TradingBot/internal/providers"
)

// Provider is the price_bars.provider value.
const Provider = "dukascopy"

const recordSize = 20

// Tick is one quote. Prices are already scaled by the point value.
type Tick struct {
	TS       time.Time
	Ask, Bid float64
	AskVol   float32
	BidVol   float32
}

// ParseBi5 decodes an hourly .bi5 file. hour is the file's UTC hour; point
// multiplies the raw integer prices (e.g. 0.001 for USDJPY). An empty file
// means no ticks in that hour.
func ParseBi5(data []byte, hour time.Time, point float64) ([]Tick, error) {
	if len(data) == 0 {
		return nil, nil
	}
	r, err := lzma.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("lzma header: %w", err)
	}
	raw, err := io.ReadAll(r)
	if err != nil {
		return nil, fmt.Errorf("lzma decode: %w", err)
	}
	if len(raw)%recordSize != 0 {
		return nil, fmt.Errorf("bi5: %d bytes is not a multiple of %d", len(raw), recordSize)
	}
	hour = hour.UTC()
	ticks := make([]Tick, 0, len(raw)/recordSize)
	for off := 0; off < len(raw); off += recordSize {
		rec := raw[off : off+recordSize]
		ms := binary.BigEndian.Uint32(rec[0:4])
		ticks = append(ticks, Tick{
			TS:     hour.Add(time.Duration(ms) * time.Millisecond),
			Ask:    float64(binary.BigEndian.Uint32(rec[4:8])) * point,
			Bid:    float64(binary.BigEndian.Uint32(rec[8:12])) * point,
			AskVol: math.Float32frombits(binary.BigEndian.Uint32(rec[12:16])),
			BidVol: math.Float32frombits(binary.BigEndian.Uint32(rec[16:20])),
		})
	}
	return ticks, nil
}

// Aggregate turns time-ordered ticks into 1-minute bid/ask OHLC bars.
// mid_c and spread are taken from the closing bid/ask of each minute.
func Aggregate(instrument string, ticks []Tick) []providers.Bar {
	var bars []providers.Bar
	var cur *providers.Bar
	for _, t := range ticks {
		m := t.TS.Truncate(time.Minute)
		if cur == nil || !cur.TS.Equal(m) {
			bars = append(bars, providers.Bar{Instrument: instrument, Provider: Provider, TS: m,
				BidO: t.Bid, BidH: t.Bid, BidL: t.Bid, AskO: t.Ask, AskH: t.Ask, AskL: t.Ask})
			cur = &bars[len(bars)-1]
		}
		cur.BidH, cur.BidL = max(cur.BidH, t.Bid), min(cur.BidL, t.Bid)
		cur.AskH, cur.AskL = max(cur.AskH, t.Ask), min(cur.AskL, t.Ask)
		cur.BidC, cur.AskC = t.Bid, t.Ask
		cur.NTicks++
	}
	for i := range bars {
		b := &bars[i]
		b.MidC = (b.BidC + b.AskC) / 2
		b.Spread = b.AskC - b.BidC
	}
	return bars
}
