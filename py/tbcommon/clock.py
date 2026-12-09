"""The only module allowed to read wall time (plan ch. 3, internal/clock/guard_test.go).

Mirrors internal/clock/clock.go: live uses the system clock; replay and sim use
a ManualClock that a driver advances event by event.
"""
from __future__ import annotations

import threading
import time
from datetime import datetime, timedelta, timezone
from enum import Enum
from typing import Protocol


class Mode(str, Enum):
    LIVE = "live"
    REPLAY = "replay"
    SIM = "sim"


class Clock(Protocol):
    def now(self) -> datetime:
        """Current time, timezone-aware UTC."""
        ...

    def sleep(self, seconds: float, stop: threading.Event | None = None) -> bool:
        """Wait `seconds` of clock time. Returns False if `stop` was set first."""
        ...

    @property
    def mode(self) -> Mode: ...


class SystemClock:
    """Live clock. Times are always UTC."""

    mode = Mode.LIVE

    def now(self) -> datetime:
        return datetime.now(timezone.utc)

    def sleep(self, seconds: float, stop: threading.Event | None = None) -> bool:
        if seconds <= 0:
            return not (stop and stop.is_set())
        if stop is None:
            time.sleep(seconds)
            return True
        return not stop.wait(seconds)


class ManualClock:
    """Clock that only moves on set()/advance(). Sleepers wake once it passes their deadline."""

    def __init__(self, start: datetime, mode: Mode = Mode.SIM) -> None:
        if mode == Mode.LIVE:
            raise ValueError("clock: manual clock cannot be live")
        if start.tzinfo is None:
            raise ValueError("clock: start must be timezone-aware")
        self._now = start.astimezone(timezone.utc)
        self._mode = mode
        self._cv = threading.Condition()

    @property
    def mode(self) -> Mode:
        return self._mode

    def now(self) -> datetime:
        with self._cv:
            return self._now

    def set(self, t: datetime) -> None:
        t = t.astimezone(timezone.utc)
        with self._cv:
            if t < self._now:
                raise ValueError(f"clock: cannot move back from {self._now} to {t}")
            self._now = t
            self._cv.notify_all()

    def advance(self, seconds: float) -> None:
        self.set(self.now() + timedelta(seconds=seconds))

    def sleep(self, seconds: float, stop: threading.Event | None = None) -> bool:
        with self._cv:
            until = self._now + timedelta(seconds=seconds)
            while self._now < until:
                if stop is not None and stop.is_set():
                    return False
                # Short real-time wait so a set `stop` is noticed without a notify.
                self._cv.wait(0.02)
            return True


def from_env(mode: str | None) -> Clock:
    """Only live can be created from the environment; replay/sim come from their drivers."""
    if mode in (None, "", Mode.LIVE.value):
        return SystemClock()
    raise ValueError(f"clock: mode {mode!r} must be created by its driver")


def utc(y: int, m: int, d: int, hh: int = 0, mm: int = 0) -> datetime:
    """Convenience constructor for fixed UTC instants (tests, defaults)."""
    return datetime(y, m, d, hh, mm, tzinfo=timezone.utc)
