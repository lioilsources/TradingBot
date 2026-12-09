import math
from datetime import datetime, timedelta, timezone

import pytest

np = pytest.importorskip("numpy")
from baselines import price_data as pdx  # noqa: E402

UTC = timezone.utc


def test_parse_prices_csv_sorts_dedups_and_skips_bad():
    text = ("ts,bid_c,ask_c,mid_c,n_ticks\n"
            "2026-01-05T00:02:00Z,1,1,151.2,3\n"
            "2026-01-05T00:00:00Z,1,1,151.0,3\n"
            "2026-01-05T00:01:00Z,1,1,,0\n"
            "2026-01-05T00:00:00+00:00,1,1,151.1,3\n\n")
    rows = pdx.parse_prices_csv(text)
    t0 = pdx.to_epoch_min(datetime(2026, 1, 5, tzinfo=UTC))
    assert rows == [(t0, 151.1), (t0 + 2, 151.2)]
    with pytest.raises(ValueError):
        pdx.parse_prices_csv("a,b\n1,2\n")
    assert pdx.parse_prices_csv("") == []


def test_grid_and_returns_mask_gaps():
    g = pdx.to_grid([(100, 1.0), (101, math.e), (103, math.e)])
    assert len(g.mid) == 4 and math.isnan(g.mid[2])
    r, m = pdx.log_returns(g)
    assert m.tolist() == [0, 1, 0, 0]
    assert r[1] == pytest.approx(1.0) and r[2] == 0 and r[3] == 0


@pytest.mark.parametrize("dt", [datetime(2026, 1, 5, 0, 0, tzinfo=UTC),   # Monday
                                datetime(2026, 1, 7, 13, 59, tzinfo=UTC),
                                datetime(2026, 3, 29, 23, 30, tzinfo=UTC),  # Sunday, EU DST day
                                datetime(1970, 1, 1, 0, 0, tzinfo=UTC)])
def test_hour_of_week_matches_weekday(dt):
    expect = dt.weekday() * 24 + dt.hour
    m = pdx.to_epoch_min(dt)
    assert pdx.hour_of_week(m) == expect
    assert int(pdx.hour_of_week(np.array([m]))[0]) == expect
    assert pdx.hour_of_week(pdx.to_epoch_min(datetime(2026, 1, 5, tzinfo=UTC))) == 0


def test_classify_delta_boundaries():
    z = np.array([-0.51, -0.5, 0.0, 0.5, 0.51, np.nan])
    assert pdx.classify(z, 0.5).tolist() == [0, 1, 1, 1, 2, -1]


def test_rolling_sigma_uses_only_previous_days():
    n = 3 * 1440
    rng = np.random.default_rng(1)
    mid = np.exp(np.cumsum(rng.normal(0, 1e-4, n)))
    g = pdx.Grid(0, mid)
    r, m = pdx.log_returns(g)
    sig = pdx.rolling_sigma(g, r, m, window_days=60, min_count=100)
    assert np.isnan(sig[:1440]).all()                      # day 0: no history
    assert sig[1440] == pytest.approx(np.std(r[1:1440], ddof=1))
    r2 = r.copy(); r2[2000] = 1.0                           # shock on day 1 ...
    g2 = pdx.Grid(0, np.exp(np.concatenate([[0], np.cumsum(r2[1:])])))
    r2b, m2 = pdx.log_returns(g2)
    s2 = pdx.rolling_sigma(g2, r2b, m2, window_days=60, min_count=100)
    assert np.allclose(s2[1440:2880], sig[1440:2880])       # ... invisible on day 1 itself
    assert s2[2880] > sig[2880] * 5


def test_z_labels_horizon_in_observed_bars():
    # bars at minutes 0..9 and 20..29 (gap 10..19); constant sigma 0.01
    rows = [(t, 100.0 * math.exp(0.01 * i)) for i, t in enumerate(list(range(10)) + list(range(20, 30)))]
    g = pdx.to_grid(rows)
    sig = np.full(len(g.mid), 0.01)
    lab = pdx.z_labels(g, sig, [1, 4], delta=0.5, window=1)
    a = lab.anchor_idx.tolist()
    assert a[:10] == list(range(10)) and a[10] == 20
    i9 = a.index(9)                                         # next observed bar is minute 20
    assert lab.z[i9, 0] == pytest.approx(1.0)
    assert lab.end_min[i9, 0] == 20
    assert lab.z[0, 1] == pytest.approx(4 * 0.01 / (2 * 0.01))  # z = 0.04/(sqrt(4)*0.01) = 2
    assert lab.cls[0].tolist() == [2, 2]
    last = a.index(29)
    assert lab.cls[last].tolist() == [-1, -1] and np.isnan(lab.z[last]).all()


def test_walk_forward_months():
    start = datetime(2024, 12, 9, tzinfo=UTC)
    end = datetime(2026, 12, 9, tzinfo=UTC)
    folds = pdx.walk_forward_months(start, end, 12)
    assert len(folds) == 12
    assert folds[0].test_start == datetime(2025, 12, 1, tzinfo=UTC)
    assert folds[-1].test_start == datetime(2026, 11, 1, tzinfo=UTC)
    assert folds[-1].test_end == datetime(2026, 12, 1, tzinfo=UTC)
    for f in folds:
        assert f.train_end == f.test_start - timedelta(minutes=4320)
        assert f.test_end > f.test_start
    # too little history -> early folds dropped
    short = pdx.walk_forward_months(datetime(2026, 6, 1, tzinfo=UTC), end, 12)
    assert all((f.train_end - datetime(2026, 6, 1, tzinfo=UTC)).days >= 90 for f in short)
    assert len(short) < 12


def test_rw_probs_and_scores():
    p = pdx.rw_normal_probs(0.5)
    assert p.sum() == pytest.approx(1.0)
    assert p[0] == pytest.approx(p[2]) and p[0] == pytest.approx(0.3085, abs=1e-4)
    y = np.array([0, 1, 2, 2, -1])
    emp = pdx.empirical_probs(y)
    assert emp.tolist() == pytest.approx([2 / 7, 2 / 7, 3 / 7])
    perfect = pdx.score(np.eye(3)[[0, 1, 2, 2, 0]], y)
    assert perfect["n"] == 4 and perfect["acc"] == 1.0 and perfect["brier"] == pytest.approx(0, abs=1e-5)
    s = pdx.score(p, y)
    assert s["logloss"] > 0 and pdx.skill(perfect, s)["logloss"] == pytest.approx(1.0, abs=1e-4)
