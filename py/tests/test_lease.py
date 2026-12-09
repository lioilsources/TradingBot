import threading
from datetime import datetime, timezone

import pytest

from tbcommon.clock import ManualClock
from tbcommon.guard_state import GuardStop
from tbcommon.lease import LeaseKeeper, LeaseLostError


class Conflict(Exception):
    status = 409


class FakeApi:
    def __init__(self, conflict_on: int | None = None) -> None:
        self.extends = 0
        self.failed: list[str] = []
        self.completed: list[dict] = []
        self.conflict_on = conflict_on
        self.called = threading.Event()

    def extend(self, job_id, worker, lease_s):
        self.extends += 1
        self.called.set()
        if self.conflict_on is not None and self.extends >= self.conflict_on:
            raise Conflict("lease expired")

    def complete(self, job_id, worker, result):
        self.completed.append(result)

    def fail(self, job_id, worker, error):
        self.failed.append(error)


def clock():
    return ManualClock(datetime(2026, 1, 1, tzinfo=timezone.utc))


def _tick(clk, api, seconds):
    api.called.clear()
    clk.advance(seconds)
    assert api.called.wait(2), "extend not called"


def test_extends_every_third_of_lease_and_completes():
    clk, api = clock(), FakeApi()
    with LeaseKeeper(api, 1, "w", 300, clk) as k:
        clk.advance(99)
        assert not api.called.wait(0.1)
        _tick(clk, api, 1)
        _tick(clk, api, 100)
        k.complete({"ok": 1})
    assert api.extends == 2 and api.completed == [{"ok": 1}] and api.failed == []


def test_exception_marks_failed():
    clk, api = clock(), FakeApi()
    with pytest.raises(ValueError):
        with LeaseKeeper(api, 1, "w", 300, clk):
            raise ValueError("boom")
    assert api.failed == ["ValueError: boom"]


def test_guard_stop_is_not_a_failure():
    clk, api = clock(), FakeApi()
    with pytest.raises(GuardStop):
        with LeaseKeeper(api, 1, "w", 300, clk):
            raise GuardStop("battery")
    assert api.failed == []


def test_conflict_sets_lost_and_check_raises():
    clk, api = clock(), FakeApi(conflict_on=1)
    with pytest.raises(LeaseLostError):
        with LeaseKeeper(api, 1, "w", 300, clk) as k:
            _tick(clk, api, 100)
            assert k.lost.wait(2)
            k.check()
    assert api.failed == []
