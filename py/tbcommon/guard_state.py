"""Flags written by tb-guard (plan ch. 18).

- `<dir>/pause`: GPU hot (>85 °C for 5 min) -> pause between batches, resume once removed.
- `<dir>/stop`:  battery below 20 % -> save checkpoint and exit 0.
Directory defaults to /run/tradingbot, overridable via TB_STATE_DIR.
"""
from __future__ import annotations

import os
from collections.abc import Callable
from pathlib import Path

from tbcommon.clock import Clock

DEFAULT_DIR = "/run/tradingbot"


class GuardStop(Exception):
    """Raised when tb-guard asks the worker to stop (battery low). Not a job failure."""


class GuardState:
    def __init__(self, state_dir: str | os.PathLike[str] | None = None) -> None:
        self.dir = Path(state_dir or os.environ.get("TB_STATE_DIR") or DEFAULT_DIR)

    def paused(self) -> bool:
        return (self.dir / "pause").exists()

    def stop_requested(self) -> bool:
        return (self.dir / "stop").exists()

    def checkpoint_gate(
        self,
        clock: Clock,
        tick: Callable[[], None] = lambda: None,
        on_stop: Callable[[], None] = lambda: None,
        poll_s: float = 30.0,
    ) -> None:
        """Call between batches. Blocks while paused (ticking the watchdog);
        on stop runs `on_stop` (save checkpoint) and raises GuardStop."""
        while True:
            if self.stop_requested():
                on_stop()
                raise GuardStop("tb-guard stop flag present")
            if not self.paused():
                return
            tick()
            clock.sleep(poll_s)
