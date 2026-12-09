"""Context handed to job handlers: clock, API, lease, guard and watchdog in one place."""
from __future__ import annotations

import os
from collections.abc import Callable
from dataclasses import dataclass, field
from pathlib import Path
from typing import Any

from tbcommon import sdnotify
from tbcommon.clock import Clock
from tbcommon.guard_state import GuardState


@dataclass
class JobCtx:
    clock: Clock
    api: Any                      # tbcommon.api.ApiClient (or a fake in tests)
    guard: GuardState
    keeper: Any | None = None     # tbcommon.lease.LeaseKeeper while a job is leased
    run_id: str = "live"
    data_dir: Path = field(default_factory=lambda: Path(os.environ.get("TB_DATA_DIR", "run/data")))
    ping: Callable[[], Any] = sdnotify.watchdog

    def between_batches(self, on_stop: Callable[[], None] = lambda: None) -> None:
        """Watchdog ping, lease check, pause while GPU hot, checkpoint+GuardStop on battery low."""
        self.ping()
        if self.keeper is not None:
            self.keeper.check()
        self.guard.checkpoint_gate(self.clock, tick=self.ping, on_stop=on_stop)
