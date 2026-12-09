from datetime import date, datetime, time, timedelta, timezone

from akshare_sidecar import mapping as m


def test_whitelist_and_aliases():
    for f in ("stock_news_global_sina", "stock_news_global_cls", "stock_news_global_em",
              "stock_news_global_futu", "stock_news_global_ths", "futures_news_shmet"):
        assert m.resolve(f) == f
    assert m.resolve("stock_info_global_cls") == "stock_news_global_cls"
    assert m.resolve("os_system") is None


def test_sina_title_from_brackets_and_shanghai_to_utc():
    rows = [{"时间": "2026-12-09 08:30:05", "内容": "【美联储维持利率不变】美联储宣布……"},
            {"时间": "2026-12-09 08:31:00", "内容": "黄金价格上涨。后续内容"}]
    out = m.map_news("stock_news_global_sina", rows)
    assert out[0] == {"title": "美联储维持利率不变", "content": "【美联储维持利率不变】美联储宣布……",
                      "published_at": "2026-12-09T00:30:05Z", "url": ""}
    assert out[1]["title"] == "黄金价格上涨"


def test_cls_separate_date_and_time():
    rows = [{"标题": "央行公告", "内容": "正文", "发布日期": date(2026, 12, 9), "发布时间": time(0, 15, 0)},
            {"标题": "x", "内容": "y", "发布日期": "2026-12-09", "发布时间": "07:59:59"}]
    out = m.map_news("stock_news_global_cls", rows)
    assert out[0]["published_at"] == "2026-12-08T16:15:00Z"   # crosses midnight to the previous UTC day
    assert out[1]["published_at"] == "2026-12-08T23:59:59Z"


def test_em_url_and_summary():
    rows = [{"标题": "T", "摘要": "S", "发布时间": "2026-12-09 10:00:00", "链接": "https://finance.eastmoney.com/a/1.html"},
            {"标题": float("nan"), "摘要": float("nan"), "发布时间": "2026-12-09 10:00:00", "链接": None}]
    out = m.map_news("stock_news_global_em", rows)
    assert out == [{"title": "T", "content": "S", "published_at": "2026-12-09T02:00:00Z",
                    "url": "https://finance.eastmoney.com/a/1.html"}]


def test_shmet_tz_aware_timestamp():
    sh = timezone(timedelta(hours=8))
    rows = [{"发布时间": datetime(2026, 12, 9, 9, 0, tzinfo=sh), "内容": "【沪金高开】沪金主力合约……"}]
    out = m.map_news("futures_news_shmet", rows)
    assert out[0]["published_at"] == "2026-12-09T01:00:00Z" and out[0]["title"] == "沪金高开"


def test_benchmark_and_spot():
    rows = [{"交易时间": date(2026, 12, 8), "晚盘价": 612.3, "早盘价": 610.1},
            {"交易时间": date(2026, 12, 9), "晚盘价": float("nan"), "早盘价": 615.0}]
    assert m.map_benchmark(rows, date(2026, 12, 9)) == [
        {"date": "2026-12-09", "slot": "AM", "value": 615.0, "currency": "CNY", "unit": "g"}]
    assert len(m.map_benchmark(rows, None)) == 3
    spot = m.map_spot([{"品种": "Au99.99", "时间": time(9, 31), "现价": 615.2, "更新时间": "2026-12-09 09:32:00"}])
    assert spot[0]["time_local"] == "09:31" and spot[0]["price"] == 615.2
