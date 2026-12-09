"""Pure row mapping for AKShare outputs (no akshare/pandas import; rows = df.to_dict("records")).

Verified against akshare 1.20.75 source (akshare/stock/research/stock_info.py, akshare/spot/spot_sge.py,
GitHub akfamily/akshare main, 2026-12-09). The plan's stock_info_global_{sina,cls,em} were renamed
to stock_news_global_*; spot_quotations_sge is now spot_realtime_sge.
"""
from __future__ import annotations

import math
import re
from datetime import date, datetime, time, timezone
from typing import Any
from zoneinfo import ZoneInfo

SH = ZoneInfo("Asia/Shanghai")

# function -> (title col, content col, datetime col(s), url col)
NEWS_FUNCS: dict[str, dict[str, Any]] = {
    # 新浪财经 7x24: columns 时间, 内容 (no title, no url)
    "stock_news_global_sina": {"title": None, "content": "内容", "ts": ("时间",), "url": None},
    # 财联社 电报: 标题, 内容, 发布日期 (date), 发布时间 (time), Asia/Shanghai
    "stock_news_global_cls": {"title": "标题", "content": "内容", "ts": ("发布日期", "发布时间"), "url": None},
    # 东方财富 全球财经快讯: 标题, 摘要, 发布时间, 链接
    "stock_news_global_em": {"title": "标题", "content": "摘要", "ts": ("发布时间",), "url": "链接"},
    # 富途 快讯: 标题, 内容, 发布时间 (formatted with process-local TZ!), 链接
    "stock_news_global_futu": {"title": "标题", "content": "内容", "ts": ("发布时间",), "url": "链接"},
    # 同花顺 全球财经直播: 标题, 内容, 发布时间 (process-local TZ!), 链接
    "stock_news_global_ths": {"title": "标题", "content": "内容", "ts": ("发布时间",), "url": "链接"},
    # 上海金属网 快讯: 发布时间 (tz-aware Asia/Shanghai), 内容 (no title, no url)
    "futures_news_shmet": {"title": None, "content": "内容", "ts": ("发布时间",), "url": None},
}
# Optional `symbol` argument per function (whitelisted values; first = default).
SYMBOLS: dict[str, tuple[str, ...]] = {
    "stock_news_global_cls": ("全部", "重点"),
    "futures_news_shmet": ("全部", "要闻", "财经", "贵金属", "小金属", "铜", "铝", "铅", "锌", "镍", "锡"),
}
# Names used in the plan (pre-rename) -> current names.
ALIASES = {
    "stock_info_global_sina": "stock_news_global_sina",
    "stock_info_global_cls": "stock_news_global_cls",
    "stock_info_global_em": "stock_news_global_em",
    "stock_info_global_futu": "stock_news_global_futu",
    "stock_info_global_ths": "stock_news_global_ths",
}

_BRACKET = re.compile(r"^\s*【([^】]{2,120})】")


def resolve(function: str) -> str | None:
    f = ALIASES.get(function, function)
    return f if f in NEWS_FUNCS else None


def _blank(v: Any) -> bool:
    return v is None or (isinstance(v, float) and math.isnan(v)) or str(v).strip() in ("", "NaT", "nan")


def to_utc_iso(v: Any, v2: Any = None) -> str | None:
    """Shanghai local date/time (str, datetime, or date + time pair) -> ISO UTC with Z."""
    if _blank(v):
        return None
    if v2 is not None and not _blank(v2):
        d = v if isinstance(v, date) else date.fromisoformat(str(v)[:10])
        t = v2 if isinstance(v2, time) else time.fromisoformat(str(v2))
        dt = datetime.combine(d, t)
    elif isinstance(v, datetime):
        dt = v
    else:
        dt = datetime.fromisoformat(str(v).strip().replace("/", "-"))
    if dt.tzinfo is None:
        dt = dt.replace(tzinfo=SH)
    return dt.astimezone(timezone.utc).isoformat().replace("+00:00", "Z")


def _title_from_content(content: str) -> str:
    m = _BRACKET.match(content)
    if m:
        return m.group(1).strip()
    first = re.split(r"[。！？!?\n]", content, maxsplit=1)[0].strip()
    return first[:80]


def map_news(function: str, rows: list[dict[str, Any]]) -> list[dict[str, Any]]:
    spec = NEWS_FUNCS[function]
    out = []
    for r in rows:
        content = "" if spec["content"] is None or _blank(r.get(spec["content"])) else str(r[spec["content"]]).strip()
        title = "" if spec["title"] is None or _blank(r.get(spec["title"])) else str(r[spec["title"]]).strip()
        if not title:
            title = _title_from_content(content)
        ts_cols = spec["ts"]
        published = to_utc_iso(*(r.get(c) for c in ts_cols))
        url = "" if spec["url"] is None or _blank(r.get(spec["url"])) else str(r[spec["url"]]).strip()
        if not title and not content:
            continue
        out.append({"title": title, "content": content, "published_at": published, "url": url})
    return out


def map_benchmark(rows: list[dict[str, Any]], on: date | None) -> list[dict[str, Any]]:
    """spot_golden_benchmark_sge: 交易时间 (date), 早盘价 (AM), 晚盘价 (PM); CNY per gram."""
    out = []
    for r in rows:
        d = r.get("交易时间")
        if _blank(d):
            continue
        d = d if isinstance(d, date) and not isinstance(d, datetime) else date.fromisoformat(str(d)[:10])
        if on is not None and d != on:
            continue
        for slot, col in (("AM", "早盘价"), ("PM", "晚盘价")):
            v = r.get(col)
            if _blank(v):
                continue
            out.append({"date": d.isoformat(), "slot": slot, "value": float(v), "currency": "CNY", "unit": "g"})
    return out


def map_spot(rows: list[dict[str, Any]]) -> list[dict[str, Any]]:
    """spot_realtime_sge(symbol): 品种, 时间 (HH:MM Shanghai, today), 现价, 更新时间 (SGE text)."""
    out = []
    for r in rows:
        if _blank(r.get("现价")):
            continue
        t = r.get("时间")
        out.append({"symbol": str(r.get("品种", "")), "time_local": t.strftime("%H:%M") if isinstance(t, time) else str(t)[:5],
                    "price": float(r["现价"]), "updated": str(r.get("更新时间", "")), "tz": "Asia/Shanghai"})
    return out
