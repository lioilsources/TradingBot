"""akshare-sidecar: FastAPI on :8111 (docker on JODA). Whitelisted AKShare calls, 20 s cache.

Run: uvicorn akshare_sidecar.app:app --host 0.0.0.0 --port 8111
Container TZ must be Asia/Shanghai: futu/ths format timestamps with the process-local zone.
"""
from __future__ import annotations

import threading
import time
from collections.abc import Callable
from datetime import date
from typing import Any

from fastapi import FastAPI, HTTPException, Query

from akshare_sidecar import mapping

TTL_S = 20.0
SGE_SYMBOLS = {"Au99.99", "Au99.95", "Au100g", "Pt99.95", "Ag(T+D)", "Au(T+D)", "mAu(T+D)",
               "Au(T+N1)", "Au(T+N2)", "Ag99.99", "iAu99.99", "Au99.5", "iAu100g", "iAu99.5"}

app = FastAPI(title="akshare-sidecar")
_cache: dict[str, tuple[float, list[dict[str, Any]]]] = {}
_locks: dict[str, threading.Lock] = {}
_glock = threading.Lock()


def _cached(key: str, fn: Callable[[], list[dict[str, Any]]]) -> list[dict[str, Any]]:
    with _glock:
        lock = _locks.setdefault(key, threading.Lock())
    with lock:  # one upstream call per key at a time
        hit = _cache.get(key)
        if hit and time.monotonic() - hit[0] < TTL_S:
            return hit[1]
        try:
            rows = fn()
        except Exception as e:
            raise HTTPException(502, f"akshare {key}: {type(e).__name__}: {e}") from e
        _cache[key] = (time.monotonic(), rows)
        return rows


def _records(df: Any) -> list[dict[str, Any]]:
    return [] if df is None else df.to_dict("records")


@app.get("/healthz")
def healthz() -> dict[str, Any]:
    import akshare as ak
    return {"ok": True, "akshare": ak.__version__}


@app.get("/news/{function}")
def news(function: str, symbol: str | None = None) -> list[dict[str, Any]]:
    f = mapping.resolve(function)
    if f is None:
        raise HTTPException(404, f"function not whitelisted: {function}")
    allowed = mapping.SYMBOLS.get(f, ())
    if symbol is not None and symbol not in allowed:
        raise HTTPException(400, f"symbol not allowed for {f}: {symbol}")
    import akshare as ak
    kw = {"symbol": symbol} if symbol else {}
    return _cached(f"news:{f}:{symbol or ''}", lambda: mapping.map_news(f, _records(getattr(ak, f)(**kw))))


@app.get("/sge/benchmark")
def sge_benchmark(on: date | None = Query(None, alias="date")) -> list[dict[str, Any]]:
    import akshare as ak
    rows = _cached("sge:benchmark", lambda: mapping.map_benchmark(_records(ak.spot_golden_benchmark_sge()), None))
    return [r for r in rows if on is None or r["date"] == on.isoformat()]


@app.get("/sge/spot")
def sge_spot(symbol: str = "Au99.99") -> list[dict[str, Any]]:
    if symbol not in SGE_SYMBOLS:
        raise HTTPException(404, f"symbol not whitelisted: {symbol}")
    import akshare as ak
    return _cached(f"sge:spot:{symbol}", lambda: mapping.map_spot(_records(ak.spot_realtime_sge(symbol=symbol))))
