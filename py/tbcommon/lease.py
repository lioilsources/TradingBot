"""Job lease keeper: extends the lease every lease_s/3 in a background thread and
marks the job failed when the body raises (plan ch. 18 "Úlohy", docs/API.md)."""
from __future__ import annotations

import logging
import threading
from types import TracebackType
from typing import Any, Protocol

from tbcommon.clock import Clock
from tbcommon.guard_state import GuardStop

log = logging.getLogger(__name__)


class JobApi(Protocol):
    def extend(self, job_id: int, worker: str, lease_s: int) -> None: ...
    def complete(self, job_id: int, worker: str, result: dict[str, Any]) -> None: ...
    def fail(self, job_id: int, worker: str, error: str) -> None: ...


class LeaseLostError(RuntimeError):
    pass


def _is_lease_lost(exc: BaseException) -> bool:
    return getattr(exc, "status", None) == 409


class LeaseKeeper:
    def __init__(self, api: JobApi, job_id: int, worker: str, lease_s: int, clock: Clock) -> None:
        self.api, self.job_id, self.worker, self.lease_s, self.clock = api, job_id, worker, lease_s, clock
        self._stop = threading.Event()
        self.lost = threading.Event()
        self.extends = 0
        self._t = threading.Thread(target=self._run, name=f"lease-{job_id}", daemon=True)
        self.completed = False

    def _run(self) -> None:
        interval = max(1.0, self.lease_s / 3)
        while self.clock.sleep(interval, self._stop):
            try:
                self.api.extend(self.job_id, self.worker, self.lease_s)
                self.extends += 1
            except Exception as e:  # network blips: retry next interval; 409: give up
                if _is_lease_lost(e):
                    log.warning("lease lost for job %s", self.job_id)
                    self.lost.set()
                    return
                log.warning("lease extend failed for job %s: %s", self.job_id, e)

    def check(self) -> None:
        """Call between batches: aborts work whose lease is gone."""
        if self.lost.is_set():
            raise LeaseLostError(f"lease lost for job {self.job_id}")

    def complete(self, result: dict[str, Any]) -> None:
        self.api.complete(self.job_id, self.worker, result)
        self.completed = True

    def __enter__(self) -> LeaseKeeper:
        self._t.start()
        return self

    def __exit__(self, et: type[BaseException] | None, ev: BaseException | None,
                 tb: TracebackType | None) -> bool:
        self._stop.set()
        self._t.join(timeout=10)
        # GuardStop: checkpoint saved, the lease simply lapses and the job is re-leased later.
        # LeaseLost: someone else may own it now; never touch it.
        if ev is not None and not isinstance(ev, (GuardStop, LeaseLostError)) and not self.lost.is_set():
            try:
                self.api.fail(self.job_id, self.worker, f"{type(ev).__name__}: {ev}")
            except Exception as e:
                log.error("could not mark job %s failed: %s", self.job_id, e)
        return False
