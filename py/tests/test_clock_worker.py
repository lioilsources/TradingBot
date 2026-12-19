import threading
from datetime import datetime, timezone

import pytest

from critic import worker as wmod
from tbcommon.api import Job
from tbcommon.clock import ManualClock, Mode, from_env, SystemClock
from tbcommon.guard_state import GuardState

T0 = datetime(2026, 1, 1, tzinfo=timezone.utc)


def test_manual_clock():
    c = ManualClock(T0, Mode.REPLAY)
    with pytest.raises(ValueError):
        ManualClock(T0, Mode.LIVE)
    c.advance(60)
    assert (c.now() - T0).total_seconds() == 60
    with pytest.raises(ValueError):
        c.set(T0)
    stop = threading.Event(); stop.set()
    assert c.sleep(10, stop) is False
    assert isinstance(from_env(""), SystemClock)
    with pytest.raises(ValueError):
        from_env("sim")


class FakeApi:
    def __init__(self, jobs):
        self.jobs, self.completed, self.failed = list(jobs), [], []

    def lease(self, worker, kinds, lease_s):
        return self.jobs.pop(0) if self.jobs else None

    def extend(self, *a): pass
    def complete(self, job_id, worker, result): self.completed.append((job_id, result))
    def fail(self, job_id, worker, error): self.failed.append((job_id, error))


def make(tmp_path, jobs, handlers):
    c = ManualClock(T0)
    api = FakeApi(jobs)
    pings = []
    w = wmod.Worker(c, api, GuardState(tmp_path), "w1", handlers=handlers, ping=lambda: pings.append(1))
    return w, api, pings


def test_loop_runs_job_and_sentiment_poll(tmp_path):
    calls = []
    h = {"score_sentiment": lambda ctx, p: calls.append(("sent", p)) or {"scored": 0},
         "holidays_refresh": lambda ctx, p: {"upserted": 3}}
    w, api, pings = make(tmp_path, [Job(7, "holidays_refresh", {"years": [2026]}, 0, "")], h)
    w.loop_once()
    assert api.completed == [(7, {"upserted": 3})] and calls == [("sent", {})] and pings


def test_failed_job_marked_and_loop_survives(tmp_path):
    def boom(ctx, p): raise RuntimeError("x")
    w, api, _ = make(tmp_path, [Job(8, "train_base_price", {}, 0, "")],
                     {"score_sentiment": lambda c, p: {}, "train_base_price": boom})
    w.loop_once()
    assert api.failed and api.failed[0][0] == 8 and not api.completed


def test_paused_worker_does_not_lease(tmp_path):
    (tmp_path / "pause").touch()
    w, api, _ = make(tmp_path, [Job(9, "holidays_refresh", {}, 0, "")], {"score_sentiment": lambda c, p: {}})
    t = threading.Thread(target=w.loop_once); t.start()
    for _ in range(100):
        w.clock.advance(30)
        t.join(0.02)
        if not t.is_alive():
            break
    assert not t.is_alive() and len(api.jobs) == 1


def test_drain_runs_all_jobs_then_exits(tmp_path):
    def boom(ctx, p): raise RuntimeError("x")
    h = {"score_sentiment": lambda c, p: {"scored": 0},
         "holidays_refresh": lambda c, p: {"upserted": 1}, "train_base_price": boom}
    jobs = [Job(1, "holidays_refresh", {}, 0, ""), Job(2, "train_base_price", {}, 0, ""),
            Job(3, "score_sentiment", {}, 0, "")]
    w, api, _ = make(tmp_path, jobs, h)
    m = w.drain(50)
    assert not api.jobs and m == {"jobs": {"ok": 2, "failed": 1}}
    assert [j for j, _ in api.completed] == [1, 3] and api.failed[0][0] == 2


def test_drain_stops_on_guard_stop_flag(tmp_path):
    (tmp_path / "stop").touch()
    w, api, _ = make(tmp_path, [Job(4, "holidays_refresh", {}, 0, "")], {"score_sentiment": lambda c, p: {}})
    assert w.drain(50) == {"jobs": {"ok": 0, "failed": 0}} and len(api.jobs) == 1


def test_drain_survives_short_api_outage(tmp_path):
    class Flaky(FakeApi):
        def __init__(self, jobs):
            super().__init__(jobs)
            self.calls = 0

        def lease(self, worker, kinds, lease_s):
            self.calls += 1
            if self.calls <= 2:
                raise ConnectionError("refused")
            return super().lease(worker, kinds, lease_s)

    c = ManualClock(T0)
    api = Flaky([Job(5, "holidays_refresh", {}, 0, "")])
    w = wmod.Worker(c, api, GuardState(tmp_path), "w1",
                    handlers={"score_sentiment": lambda c, p: {}, "holidays_refresh": lambda c, p: {}},
                    ping=lambda: None)
    t = threading.Thread(target=lambda: setattr(w, "m", w.drain(50))); t.start()
    for _ in range(200):
        c.advance(30)
        t.join(0.02)
        if not t.is_alive():
            break
    assert not t.is_alive() and w.m == {"jobs": {"ok": 1, "failed": 0}}
