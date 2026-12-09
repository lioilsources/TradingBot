"""BASE_PRICE (plan ch. 11): small sequence model on prices only.

Inputs per anchor t: last 240 one-minute log returns (calendar grid, gaps = 0 + mask channel,
scaled by sigma_1m), hour-of-week embedding, vol_level (GET /v1/vol-level; empty until F2 ->
local fallback, see price_data.vol_feature), instrument embedding.
Targets: class of z per horizon {15m, 1h, 4h, 1d, 3d}, delta = 0.5 (see price_data docstring).
Evaluation: monthly walk-forward over the last 12 months, training on everything before each
month (warm start from the previous fold, documented shortcut to save notebook time),
metrics per instrument x horizon vs BASE_RW (N(0,1) and empirical-frequency variants).
Fits 4 GB VRAM easily (~0.1 M params, AMP fp16 on CUDA); CPU fallback.
"""
from __future__ import annotations

import hashlib
import json
import logging
import math
import os
import subprocess
from dataclasses import dataclass
from datetime import datetime, timedelta
from pathlib import Path
from typing import Any

import numpy as np

from baselines import price_data as pd_
from tbcommon.checkpoint import CheckpointManager
from tbcommon.jobctx import JobCtx

log = logging.getLogger(__name__)

DEFAULT_INSTRUMENTS = ["USDJPY", "USDCNH", "XAUUSD", "XAGUSD", "XPTUSD", "XPDUSD"]
HKEYS = list(pd_.HORIZONS)
HMIN = [pd_.HORIZONS[k] for k in HKEYS]
CHUNK_DAYS = 90


@dataclass
class Cfg:
    stride: int = int(os.environ.get("TB_BP_STRIDE", "5"))           # anchor every n bars
    batch: int = int(os.environ.get("TB_BP_BATCH", "512"))
    steps_first: int = int(os.environ.get("TB_BP_STEPS_FIRST", "6000"))
    steps_fold: int = int(os.environ.get("TB_BP_STEPS_FOLD", "1500"))
    lr: float = 1e-3
    hidden: int = 96
    months: int = 12


@dataclass
class InstData:
    name: str
    grid: pd_.Grid
    x_ret: np.ndarray        # float32, ret / sigma, clipped
    x_mask: np.ndarray       # float32
    vol: np.ndarray          # float32 per grid index
    labels: pd_.Labels
    anchor_min: np.ndarray   # epoch minute per anchor


# ---------------- data ----------------

def _fetch_chunked(ctx: JobCtx, inst: str, start: datetime, end: datetime) -> list[tuple[int, float]]:
    """Download in 90-day chunks; chunks fully older than 2 days are cached on disk."""
    cache = ctx.data_dir / "prices"
    cache.mkdir(parents=True, exist_ok=True)
    rows: list[tuple[int, float]] = []
    t = start
    while t < end:
        u = min(t + timedelta(days=CHUNK_DAYS), end)
        f = cache / f"{inst}_{t:%Y%m%dT%H%M}_{u:%Y%m%dT%H%M}.csv"
        if f.exists():
            text = f.read_text()
        else:
            text = ctx.api.prices_csv(inst, t, u)
            if u < ctx.clock.now() - timedelta(days=2):
                f.write_text(text)
        rows.extend(pd_.parse_prices_csv(text))
        ctx.between_batches()
        t = u
    return sorted(dict(rows).items())


def _vol_from_api(ctx: JobCtx, inst: str, g: pd_.Grid) -> np.ndarray | None:
    rows = ctx.api.vol_level(inst)
    if not rows:
        return None
    by_day = {r["date"][:10]: float(r["level"]) for r in rows if r.get("level")}
    days = g.minutes // pd_.MIN_PER_DAY
    d0 = int(days[0])
    lvl = np.zeros(int(days[-1]) - d0 + 1, dtype=np.float32)
    for d in range(d0, int(days[-1]) + 1):
        # use the previous day's level (known before the anchor's day starts)
        key = pd_.from_epoch_min((d - 1) * pd_.MIN_PER_DAY).strftime("%Y-%m-%d")
        if by_day.get(key, 0) > 0:
            lvl[d - d0] = math.log(by_day[key])
    out = lvl[days - d0]
    return out


def load_instrument(ctx: JobCtx, inst: str, start: datetime, end: datetime, cfg: Cfg) -> InstData | None:
    rows = _fetch_chunked(ctx, inst, start, end)
    if len(rows) < 10 * pd_.MIN_PER_DAY:
        log.warning("BASE_PRICE: too little data for %s (%d bars), skipped", inst, len(rows))
        return None
    g = pd_.to_grid(rows)
    ret, mask = pd_.log_returns(g)
    sig = pd_.rolling_sigma(g, ret, mask)
    with np.errstate(invalid="ignore", divide="ignore"):
        xr = np.clip(np.nan_to_num(ret / sig), -10, 10).astype(np.float32)
    vol = _vol_from_api(ctx, inst, g)
    if vol is None:
        vol = pd_.vol_feature(sig)
    lab = pd_.z_labels(g, sig, HMIN, stride=cfg.stride)
    return InstData(inst, g, xr, mask, vol, lab, g.start_min + lab.anchor_idx)


# ---------------- model ----------------

def build_model(n_inst: int, hidden: int = 96) -> Any:
    import torch
    from torch import nn

    class Net(nn.Module):
        def __init__(self) -> None:
            super().__init__()
            self.conv = nn.Sequential(
                nn.Conv1d(2, 32, 5, padding=2), nn.GELU(),
                nn.Conv1d(32, 32, 5, stride=2, padding=2), nn.GELU())
            self.gru = nn.GRU(32, hidden, batch_first=True)
            self.how = nn.Embedding(168, 8)
            self.inst = nn.Embedding(max(n_inst, 1), 4)
            self.head = nn.Sequential(nn.Linear(hidden + 8 + 4 + 1, 128), nn.GELU(),
                                      nn.Linear(128, len(HMIN) * 3))

        def forward(self, x: torch.Tensor, how: torch.Tensor, inst: torch.Tensor,
                    vol: torch.Tensor) -> torch.Tensor:
            h = self.conv(x.transpose(1, 2)).transpose(1, 2)
            _, hn = self.gru(h)
            f = torch.cat([hn[-1], self.how(how), self.inst(inst), vol[:, None]], dim=1)
            return self.head(f).view(-1, len(HMIN), 3)

    return Net()


def _batch(data: list[InstData], sel: np.ndarray, torch: Any, dev: Any) -> tuple[Any, ...]:
    """sel: (n, 2) array of (instrument index, anchor index)."""
    xs, hows, insts, vols, ys = [], [], [], [], []
    off = np.arange(-pd_.WINDOW + 1, 1)
    for i in np.unique(sel[:, 0]):
        d = data[i]
        a = sel[sel[:, 0] == i, 1]
        gi = d.labels.anchor_idx[a]
        win = gi[:, None] + off
        xs.append(np.stack([d.x_ret[win], d.x_mask[win]], axis=-1))
        hows.append(pd_.hour_of_week(d.anchor_min[a]))
        insts.append(np.full(len(a), i))
        vols.append(d.vol[gi])
        ys.append(d.labels.cls[a])
    t = lambda v, dt: torch.as_tensor(np.concatenate(v), dtype=dt, device=dev)  # noqa: E731
    return (t(xs, torch.float32), t(hows, torch.long), t(insts, torch.long),
            t(vols, torch.float32), t(ys, torch.long))


def _select(data: list[InstData], fn: Any) -> np.ndarray:
    parts = [np.stack([np.full(m.sum(), i), np.flatnonzero(m)], axis=1)
             for i, d in enumerate(data) if (m := fn(d)).any()]
    return np.concatenate(parts) if parts else np.empty((0, 2), dtype=np.int64)


def _train_mask(test_start_min: int, train_end_min: int):  # type: ignore[no-untyped-def]
    def f(d: InstData) -> np.ndarray:
        valid_end = np.where(d.labels.cls >= 0, d.labels.end_min, 0).max(axis=1)
        return (d.anchor_min < train_end_min) & (valid_end < test_start_min) & (d.labels.cls >= 0).any(axis=1)
    return f


# ---------------- run ----------------

def git_short_sha() -> str:
    sha = os.environ.get("TB_GIT_SHA")
    if sha:
        return sha[:12]
    try:
        out = subprocess.run(["git", "rev-parse", "--short", "HEAD"], capture_output=True, text=True,
                             cwd=Path(__file__).resolve().parent, timeout=5)
        return out.stdout.strip() or "nogit"
    except (OSError, subprocess.SubprocessError):
        return "nogit"


def run(ctx: JobCtx, payload: dict[str, Any]) -> dict[str, Any]:
    import torch
    from torch import nn

    cfg = Cfg()
    insts = list(payload.get("instruments") or DEFAULT_INSTRUMENTS)
    years = float(payload.get("years", 2))
    end = ctx.clock.now().replace(hour=0, minute=0, second=0, microsecond=0)  # whole days: stable keys
    start = end - timedelta(days=round(365 * years))
    key = hashlib.sha1(json.dumps([insts, years, end.isoformat()]).encode()).hexdigest()[:12]
    ckm = CheckpointManager(ctx.data_dir / "ckpt" / "base_price" / key, ctx.clock)

    data = [d for i in insts if (d := load_instrument(ctx, i, start, end, cfg)) is not None]
    if not data:
        raise RuntimeError("BASE_PRICE: no instrument has data")
    names = [d.name for d in data]
    folds = pd_.walk_forward_months(start, end, cfg.months)

    dev = torch.device("cuda" if torch.cuda.is_available() else "cpu")
    amp = dev.type == "cuda"
    model = build_model(len(data), cfg.hidden).to(dev)
    opt = torch.optim.AdamW(model.parameters(), lr=cfg.lr, weight_decay=1e-4)
    scaler = torch.amp.GradScaler("cuda", enabled=amp)
    loss_fn = nn.CrossEntropyLoss(ignore_index=-1)
    rng = np.random.default_rng(0)

    state: dict[str, Any] = {"fold": 0, "step": 0, "results": {}}
    if (p := ckm.latest()) is not None:
        ck = torch.load(p, map_location=dev, weights_only=False)
        model.load_state_dict(ck["model"]); opt.load_state_dict(ck["opt"]); scaler.load_state_dict(ck["scaler"])
        state = ck["state"]
        rng.bit_generator.state = ck["rng"]
        log.info("BASE_PRICE resumed from %s at fold %s step %s", p.name, state["fold"], state["step"])

    def save() -> None:
        ckm.save(lambda f: torch.save({"model": model.state_dict(), "opt": opt.state_dict(),
                                       "scaler": scaler.state_dict(), "state": state,
                                       "rng": rng.bit_generator.state}, f))

    def train(sel: np.ndarray, steps: int) -> None:
        model.train()
        while state["step"] < steps:
            b = sel[rng.integers(0, len(sel), cfg.batch)]
            x, how, ii, vol, y = _batch(data, b, torch, dev)
            with torch.autocast(dev.type, dtype=torch.float16, enabled=amp):
                out = model(x, how, ii, vol)
                loss = loss_fn(out.float().reshape(-1, 3), y.reshape(-1))
            opt.zero_grad(set_to_none=True)
            scaler.scale(loss).backward()
            scaler.unscale_(opt)
            nn.utils.clip_grad_norm_(model.parameters(), 1.0)
            scaler.step(opt); scaler.update()
            state["step"] += 1
            if ckm.due():
                save()
            ctx.between_batches(on_stop=save)

    @torch.no_grad()
    def predict(sel: np.ndarray) -> np.ndarray:
        model.eval()
        out = []
        for k in range(0, len(sel), 4096):
            x, how, ii, vol, _ = _batch(data, sel[k:k + 4096], torch, dev)
            with torch.autocast(dev.type, dtype=torch.float16, enabled=amp):
                out.append(torch.softmax(model(x, how, ii, vol).float(), -1).cpu().numpy())
            ctx.between_batches(on_stop=save)
        return np.concatenate(out) if out else np.empty((0, len(HMIN), 3))

    # walk-forward
    while state["fold"] < len(folds):
        f = folds[state["fold"]]
        ts, te, tr = (pd_.to_epoch_min(x) for x in (f.test_start, f.test_end, f.train_end))
        tr_sel = _select(data, _train_mask(ts, tr))
        te_sel = _select(data, lambda d: (d.anchor_min >= ts) & (d.anchor_min < te))
        train(tr_sel, cfg.steps_first if state["fold"] == 0 else cfg.steps_fold)
        probs = predict(te_sel)
        month = f.test_start.strftime("%Y-%m")
        rw = pd_.rw_normal_probs()
        for i, d in enumerate(data):
            m = te_sel[:, 0] == i
            if not m.any():
                continue
            tri = tr_sel[tr_sel[:, 0] == i, 1]
            y = d.labels.cls[te_sel[m, 1]]
            for j, hk in enumerate(HKEYS):
                yj = y[:, j]
                state["results"].setdefault(d.name, {}).setdefault(hk, []).append({
                    "month": month, "model": pd_.score(probs[m, j], yj), "rw_normal": pd_.score(rw, yj),
                    "rw_empirical": pd_.score(pd_.empirical_probs(d.labels.cls[tri, j]), yj)})
        state["fold"] += 1
        state["step"] = 0
        save()

    metrics = summarize(state["results"], names, [f.test_start.strftime("%Y-%m") for f in folds])

    # final fit on everything whose labels are known, then upload
    if state.get("final_done") is not True:
        now_min = pd_.to_epoch_min(end)
        train(_select(data, _train_mask(now_min, now_min)), cfg.steps_fold)
        state["final_done"] = True
        save()
    version = f"{ctx.clock.now():%Y-%m-%d}+{git_short_sha()}"
    out = ctx.data_dir / "artifacts" / f"base_price-{version}.pt"
    out.parent.mkdir(parents=True, exist_ok=True)
    torch.save({"model": model.state_dict(), "instruments": names, "horizons": HKEYS,
                "delta": pd_.DELTA, "window": pd_.WINDOW, "hidden": cfg.hidden,
                "data_end": end.isoformat(), "version": version}, out)
    ctx.between_batches()
    meta = ctx.api.upload_artifact(str(out), ctx.run_id, "BASE_PRICE", version, metrics)
    return {"version": version, "artifact": meta, "n_folds": len(folds), "instruments": names}


def _pool(scores: list[dict[str, float]]) -> dict[str, float]:
    n = sum(s["n"] for s in scores)
    out: dict[str, float] = {"n": n}
    for k in ("logloss", "brier", "acc"):
        out[k] = float(sum(s[k] * s["n"] for s in scores if s["n"]) / n) if n else float("nan")
    return out


def summarize(results: dict[str, dict[str, list[dict[str, Any]]]], names: list[str],
              months: list[str]) -> dict[str, Any]:
    """Walk-forward metrics per instrument x horizon, pooled over months (n-weighted)."""
    per: dict[str, Any] = {}
    for inst in names:
        for hk, folds in results.get(inst, {}).items():
            if not folds:
                continue
            m, r1, r2 = (_pool([f[k] for f in folds]) for k in ("model", "rw_normal", "rw_empirical"))
            per.setdefault(inst, {})[hk] = {
                **m, "rw_normal": r1, "rw_empirical": r2,
                "skill_vs_rw_normal": pd_.skill(m, r1), "skill_vs_rw_empirical": pd_.skill(m, r2),
                "months": {f["month"]: f["model"]["n"] for f in folds}}
    return {"model": "BASE_PRICE", "delta": pd_.DELTA, "horizons": HKEYS, "window": pd_.WINDOW,
            "walk_forward_months": months, "per": per,
            "notes": "z = log-return over h observed 1m bars / (sqrt(h)*sigma_1m 60d); "
                     "vol_level fallback = log(sigma_60d / expanding mean) until F2; "
                     "BASE_RW: rw_normal = N(0,1) class probs, rw_empirical = train-window frequencies"}
