package akshare

import (
	"testing"
	"time"

	"github.com/lioilsources/TradingBot/internal/feeds"
	"github.com/lioilsources/TradingBot/internal/store/db"
)

func TestParse(t *testing.T) {
	body := []byte(`[
	 {"title":"","content":"【央行开展逆回购】中国人民银行今日开展1000亿元7天期逆回购操作。","published_at":"2026-12-09 09:20:00","url":""},
	 {"title":"黄金突破","content":"现货黄金日内上涨1%。","published_at":"2026-12-09T01:21:00Z","url":"https://www.cls.cn/detail/1?utm_source=x"},
	 {"title":"","content":"","published_at":"","url":""}]`)
	src := db.Source{ID: 4, Lang: "zh", Tz: "Asia/Shanghai"}
	now := time.Date(2026, 12, 9, 1, 22, 0, 0, time.UTC)
	rows, err := Parse(body, src, "stock_info_global_cls", now, feeds.Contamination{})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("got %d rows", len(rows))
	}
	a := rows[0]
	if a.Title != "【央行开展逆回购】中国人民银行今日开展1000亿元7天期逆回购操作" || a.Lang != "zh" || a.Status != "fetched" || a.Body == "" {
		t.Errorf("row %+v", a)
	}
	if a.PublishedAt == nil || !a.PublishedAt.Equal(time.Date(2026, 12, 9, 1, 20, 0, 0, time.UTC)) || a.PublishedPrecision != feeds.PrecSecond {
		t.Errorf("published %v %s", a.PublishedAt, a.PublishedPrecision)
	}
	if a.Url[:len(Prefix)] != Prefix {
		t.Errorf("synthetic url %s", a.Url)
	}
	again, _ := Parse(body, src, "stock_info_global_cls", now.Add(time.Minute), feeds.Contamination{})
	if again[0].UrlHash != a.UrlHash {
		t.Error("synthetic url must be stable")
	}
	if rows[1].Url != "https://www.cls.cn/detail/1" {
		t.Errorf("url %s", rows[1].Url)
	}
}
