"""Pure (numpy-only) data logic for BASE_PRICE: CSV parsing, minute grid, sigma, z labels,
walk-forward splits and scoring. No torch here so it is unit-testable anywhere.

Documented approximations until F2 (vol_profile, market time):
- Horizon h is counted in *observed 1-minute bars* (h bars ahead in the compacted series),
  which approximates market minutes for the 24x5 instruments (weekends have no bars).
- sigma_h = sqrt(h) * sigma_1m, sigma_1m = std of valid 1m log returns over the 60 calendar
  days strictly before the anchor's UTC day (no look-ahead). z = log(P[t+h]/P[t]) / sigma_h.
- Classes with delta = 0.5: down (z < -delta) = 0, flat = 1, up (z > delta) = 2.
"""
from __future__ import annotations

import calendar
import math
from dataclasses import dataclass
from datetime import datetime, timedelta, timezone

import numpy as np

HORIZONS: dict[str, int] = {"15m": 15, "1h": 60, "4h": 240, "1d": 1440, "3d": 4320}
DELTA = 0.5
WINDOW = 240
DOWN, FLAT, UP = 0, 1, 2
MIN_PER_DAY = 1440


def to_epoch_min(t: datetime) -> int:
    return int(t.timestamp()) // 60


def from_epoch_min(m: int) -> datetime:
    return datetime(1970, 1, 1, tzinfo=timezone.utc) + timedelta(minutes=int(m))


def parse_prices_csv(text: str) -> list[tuple[int, float]]:
    """`ts,bid_c,ask_c,mid_c,n_ticks` (docs/API.md) -> sorted [(epoch_minute, mid)].
    Rows with an empty/invalid mid are dropped; duplicate minutes keep the last row."""
    lines = [ln for ln in text.splitlines() if ln.strip()]
    if not lines:
        return []
    head = [h.strip() for h in lines[0].split(",")]
    if "ts" not in head or "mid_c" not in head:
        raise ValueError(f"unexpected prices CSV header: {lines[0]!r}")
    i_ts, i_mid = head.index("ts"), head.index("mid_c")
    out: dict[int, float] = {}
    for ln in lines[1:]:
        cols = ln.split(",")
        try:
            mid = float(cols[i_mid])
        except (ValueError, IndexError):
            continue
        if not math.isfinite(mid) or mid <= 0:
            continue
        ts = datetime.fromisoformat(cols[i_ts].strip().replace("Z", "+00:00"))
        if ts.tzinfo is None:
            ts = ts.replace(tzinfo=timezone.utc)
        out[to_epoch_min(ts)] = mid
    return sorted(out.items())


@dataclass
class Grid:
    start_min: int          # epoch minute of index 0
    mid: np.ndarray         # float64, NaN where no bar

    @property
    def minutes(self) -> np.ndarray:
        return self.start_min + np.arange(len(self.mid), dtype=np.int64)


def to_grid(rows: list[tuple[int, float]]) -> Grid:
    if not rows:
        return Grid(0, np.empty(0))
    t0, t1 = rows[0][0], rows[-1][0]
    mid = np.full(t1 - t0 + 1, np.nan)
    ts = np.fromiter((r[0] for r in rows), dtype=np.int64, count=len(rows))
    mid[ts - t0] = np.fromiter((r[1] for r in rows), dtype=np.float64, count=len(rows))
    return Grid(t0, mid)


def log_returns(g: Grid) -> tuple[np.ndarray, np.ndarray]:
    """1m log returns on the calendar grid; gaps -> 0 with mask 0."""
    r = np.zeros(len(g.mid), dtype=np.float64)
    ok = np.zeros(len(g.mid), dtype=bool)
    if len(g.mid) > 1:
        a, b = g.mid[:-1], g.mid[1:]
        ok[1:] = np.isfinite(a) & np.isfinite(b)
        r[1:][ok[1:]] = np.log(b[ok[1:]] / a[ok[1:]])
    return r, ok.astype(np.float32)


def hour_of_week(epoch_min: np.ndarray | int) -> np.ndarray | int:
    """0..167, Monday 00:00 UTC = 0. 1970-01-01 was a Thursday (= hour 72)."""
    return (np.asarray(epoch_min) // 60 + 72) % 168 if isinstance(epoch_min, np.ndarray) \
        else (int(epoch_min) // 60 + 72) % 168


def rolling_sigma(g: Grid, ret: np.ndarray, mask: np.ndarray,
                  window_days: int = 60, min_count: int = 1000) -> np.ndarray:
    """sigma_1m per grid index from days strictly before the index's UTC day."""
    n = len(ret)
    if n == 0:
        return np.empty(0)
    day = (g.minutes // MIN_PER_DAY) - g.start_min // MIN_PER_DAY
    nd = int(day[-1]) + 1
    w = mask.astype(np.float64)
    c = np.bincount(day, weights=w, minlength=nd)
    s1 = np.bincount(day, weights=ret * w, minlength=nd)
    s2 = np.bincount(day, weights=ret * ret * w, minlength=nd)
    cc, c1, c2 = (np.concatenate([[0.0], np.cumsum(x)]) for x in (c, s1, s2))
    d = np.arange(nd)
    lo = np.maximum(d - window_days, 0)
    cnt, m1, m2 = cc[d] - cc[lo], c1[d] - c1[lo], c2[d] - c2[lo]
    with np.errstate(invalid="ignore", divide="ignore"):
        var = (m2 - m1 * m1 / cnt) / (cnt - 1)
    sig = np.where(cnt >= min_count, np.sqrt(np.maximum(var, 0)), np.nan)
    sig[sig == 0] = np.nan
    return sig[day]


def vol_feature(sig: np.ndarray) -> np.ndarray:
    """Fallback vol_level until F2: log(sigma_60d / expanding mean of sigma_60d)."""
    ok = np.isfinite(sig)
    cs = np.cumsum(np.where(ok, sig, 0.0))
    cn = np.cumsum(ok)
    with np.errstate(invalid="ignore", divide="ignore"):
        mean = cs / cn
        out = np.log(sig / mean)
    return np.where(np.isfinite(out), out, 0.0).astype(np.float32)


def classify(z: np.ndarray, delta: float = DELTA) -> np.ndarray:
    c = np.full(z.shape, FLAT, dtype=np.int8)
    c[z > delta] = UP
    c[z < -delta] = DOWN
    c[~np.isfinite(z)] = -1
    return c


@dataclass
class Labels:
    anchor_idx: np.ndarray   # grid indices of anchors
    z: np.ndarray            # (n, H) float, NaN when unavailable
    cls: np.ndarray          # (n, H) int8, -1 when unavailable
    end_min: np.ndarray      # (n, H) epoch minute of label end bar, int64 max when unavailable


def z_labels(g: Grid, sig: np.ndarray, horizons: list[int], delta: float = DELTA,
             stride: int = 1, window: int = WINDOW) -> Labels:
    """Anchors = observed bars (every `stride`-th) with a full input window and finite sigma."""
    pos = np.flatnonzero(np.isfinite(g.mid))
    k = np.arange(0, len(pos), stride)
    k = k[(pos[k] >= window - 1) & np.isfinite(sig[pos[k]])]
    a = pos[k]
    nh = len(horizons)
    z = np.full((len(k), nh), np.nan)
    end = np.full((len(k), nh), np.iinfo(np.int64).max, dtype=np.int64)
    for j, h in enumerate(horizons):
        kk = k + h
        ok = kk < len(pos)
        e = pos[kk[ok]]
        z[ok, j] = np.log(g.mid[e] / g.mid[a[ok]]) / (math.sqrt(h) * sig[a[ok]])
        end[ok, j] = g.start_min + e
    return Labels(a, z, classify(z, delta), end)


# --- walk-forward ---

@dataclass(frozen=True)
class Fold:
    test_start: datetime
    test_end: datetime
    train_end: datetime   # = test_start - embargo; train anchors must also have label end < test_start


def _add_month(t: datetime) -> datetime:
    y, m = (t.year + 1, 1) if t.month == 12 else (t.year, t.month + 1)
    return t.replace(year=y, month=m, day=1)


def walk_forward_months(data_start: datetime, data_end: datetime, n_months: int = 12,
                        embargo_min: int = max(HORIZONS.values()),
                        min_train_days: int = 90) -> list[Fold]:
    """Monthly test folds covering the last `n_months` complete calendar months before
    data_end (plus nothing partial); training = everything before each month minus embargo."""
    last = data_end.replace(day=1, hour=0, minute=0, second=0, microsecond=0)  # current month start
    starts: list[datetime] = []
    t = last
    for _ in range(n_months):
        y, m = (t.year - 1, 12) if t.month == 1 else (t.year, t.month - 1)
        t = t.replace(year=y, month=m)
        starts.append(t)
    folds = []
    for s in sorted(starts):
        te = s - timedelta(minutes=embargo_min)
        if (te - data_start).days < min_train_days:
            continue
        folds.append(Fold(s, _add_month(s), te))
    return folds


def month_days(t: datetime) -> int:
    return calendar.monthrange(t.year, t.month)[1]


# --- baselines and metrics ---

def _phi(x: float) -> float:
    return 0.5 * (1.0 + math.erf(x / math.sqrt(2.0)))


def rw_normal_probs(delta: float = DELTA) -> np.ndarray:
    """BASE_RW 'no change': z ~ N(0, 1) -> [p_down, p_flat, p_up]."""
    p_up = 1.0 - _phi(delta)
    p_down = _phi(-delta)
    return np.array([p_down, 1.0 - p_up - p_down, p_up])


def empirical_probs(cls: np.ndarray) -> np.ndarray:
    """Climatological class frequencies (Laplace-smoothed) of a training window."""
    c = cls[cls >= 0]
    return (np.bincount(c, minlength=3) + 1.0) / (len(c) + 3.0)


def score(probs: np.ndarray, y: np.ndarray, eps: float = 1e-6) -> dict[str, float]:
    """probs (n,3) or (3,), y (n,) in {0,1,2}; -1 rows ignored."""
    ok = y >= 0
    y = y[ok].astype(np.int64)
    n = len(y)
    if n == 0:
        return {"n": 0, "logloss": float("nan"), "brier": float("nan"), "acc": float("nan")}
    p = np.broadcast_to(probs, (len(ok), 3))[ok] if probs.ndim == 1 else probs[ok]
    p = np.clip(p, eps, 1.0)
    p = p / p.sum(axis=1, keepdims=True)
    onehot = np.eye(3)[y]
    return {
        "n": int(n),
        "logloss": float(-np.mean(np.log(p[np.arange(n), y]))),
        "brier": float(np.mean(np.sum((p - onehot) ** 2, axis=1))),
        "acc": float(np.mean(np.argmax(p, axis=1) == y)),
    }


def skill(model: dict[str, float], ref: dict[str, float]) -> dict[str, float]:
    out = {}
    for k in ("logloss", "brier"):
        r = ref.get(k, float("nan"))
        out[k] = float(1.0 - model[k] / r) if r and math.isfinite(r) else float("nan")
    return out
