"""tb-critic: notebook worker main loop (plan ch. 18), run by systemd as `python -m critic.worker`.

- sd_notify READY=1 on start, WATCHDOG=1 every loop iteration and between batches (WatchdogSec=120).
- Leases jobs train_base_price / score_sentiment / holidays_refresh; idle sleep 30 s.
- Sentiment todo is drained every 5 min even without a job; a score_sentiment job only makes it sooner.
- tb-guard flags: pause -> no new GPU work, running jobs wait between batches;
  stop -> running job checkpoints and the process exits 0; while the flag exists after a
  restart the worker idles without leasing.
- `--drain` (SPARK batch via spark-broker): score the sentiment todo, run queued jobs
  until none is left or `--max-minutes` passes, print a metrics JSON line, exit.
"""
from __future__ import annotations

import argparse
import json
import logging
import os
import signal
import socket
import sys
import threading
from collections.abc import Callable
from datetime import datetime, timedelta
from typing import Any

from tbcommon import sdnotify
from tbcommon.clock import Clock, from_env
from tbcommon.guard_state import GuardState, GuardStop
from tbcommon.jobctx import JobCtx
from tbcommon.lease import LeaseKeeper, LeaseLostError

log = logging.getLogger("tb-critic")

KINDS = ["train_base_price", "score_sentiment", "holidays_refresh"]
LEASE_S = int(os.environ.get("TB_LEASE_S", "600"))
IDLE_S = 30.0
SENT_EVERY_S = 300.0
DRAIN_RETRIES = 5


def _handlers() -> dict[str, Callable[[JobCtx, dict[str, Any]], dict[str, Any]]]:
    from baselines import base_price, base_sent, holidays

    def sent(ctx: JobCtx, payload: dict[str, Any]) -> dict[str, Any]:
        since = payload.get("since")
        return base_sent.run_scoring(ctx, datetime.fromisoformat(since.replace("Z", "+00:00")) if since else None)

    return {"train_base_price": base_price.run, "score_sentiment": sent, "holidays_refresh": holidays.run}


class Worker:
    def __init__(self, clock: Clock, api: Any, guard: GuardState, worker_id: str,
                 handlers: dict[str, Callable[[JobCtx, dict[str, Any]], dict[str, Any]]] | None = None,
                 ping: Callable[[], Any] = sdnotify.watchdog) -> None:
        self.clock, self.api, self.guard, self.id, self.ping = clock, api, guard, worker_id, ping
        self.handlers = handlers or _handlers()
        self.stop = threading.Event()
        self.next_sent: datetime = clock.now()
        self.done = self.failed = 0

    def ctx(self, keeper: LeaseKeeper | None = None) -> JobCtx:
        return JobCtx(clock=self.clock, api=self.api, guard=self.guard, keeper=keeper, ping=self.ping)

    def poll_sentiment(self) -> None:
        try:
            r = self.handlers["score_sentiment"](self.ctx(), {})
            if r.get("scored"):
                log.info("sentiment: %s", r)
        except GuardStop:
            raise
        except Exception as e:  # sentiment polling must never kill the loop
            log.exception("sentiment poll failed: %s", e)
        self.next_sent = self.clock.now() + timedelta(seconds=SENT_EVERY_S)

    def run_job(self) -> bool:
        """Lease and run one job. Returns True if a job was processed."""
        job = self.api.lease(self.id, KINDS, LEASE_S)
        if job is None:
            return False
        self.done += 1
        log.info("job %s %s attempts=%s", job.id, job.kind, job.attempts)
        sdnotify.status(f"job {job.id} {job.kind}")
        try:
            with LeaseKeeper(self.api, job.id, self.id, LEASE_S, self.clock) as k:
                result = self.handlers[job.kind](self.ctx(k), job.payload)
                k.check()
                k.complete(result)
        except LeaseLostError as e:
            log.warning("%s", e)
        except GuardStop:
            raise
        except Exception:
            self.failed += 1
            log.exception("job %s failed", job.id)  # LeaseKeeper already marked it failed
        if job.kind == "score_sentiment":
            self.next_sent = self.clock.now() + timedelta(seconds=SENT_EVERY_S)
        sdnotify.status("idle")
        return True

    def loop_once(self) -> None:
        self.ping()
        if self.guard.stop_requested() or self.guard.paused():
            self.clock.sleep(IDLE_S, self.stop)
            return
        if self.clock.now() >= self.next_sent:
            self.poll_sentiment()
        try:
            busy = self.run_job()
        except GuardStop:
            raise
        except Exception as e:  # API unreachable etc.: retry after idle sleep
            log.warning("lease failed: %s", e)
            busy = False
        if not busy:
            self.clock.sleep(IDLE_S, self.stop)

    def drain(self, max_minutes: float) -> dict[str, Any]:
        """One batch: sentiment todo, then queued jobs until none is left or time is up.
        Errors propagate (non-zero exit -> broker reports the job failed)."""
        deadline = self.clock.now() + timedelta(minutes=max_minutes)
        try:
            self.poll_sentiment()
            errors = 0
            while not self.stop.is_set() and self.clock.now() < deadline and not self.guard.stop_requested():
                try:
                    if not self.run_job():
                        break
                    errors = 0
                except GuardStop:
                    raise
                except Exception as e:  # API restart (deploy) etc.: wait and retry a few times
                    errors += 1
                    if errors > DRAIN_RETRIES:
                        raise
                    log.warning("lease failed (%d/%d): %s", errors, DRAIN_RETRIES, e)
                    self.clock.sleep(IDLE_S, self.stop)
        except GuardStop:
            log.warning("tb-guard stop: checkpoint saved")
        return {"jobs": {"ok": self.done - self.failed, "failed": self.failed}}

    def run(self) -> int:
        sdnotify.ready()
        try:
            while not self.stop.is_set():
                self.loop_once()
        except GuardStop:
            log.warning("tb-guard stop: checkpoint saved, exiting 0")
        sdnotify.stopping()
        return 0


def main(argv: list[str] | None = None) -> int:
    ap = argparse.ArgumentParser(prog="critic.worker")
    ap.add_argument("--drain", action="store_true", help="run queued jobs once and exit (SPARK batch)")
    ap.add_argument("--max-minutes", type=float, default=50.0, help="time budget for --drain")
    args = ap.parse_args(argv)
    logging.basicConfig(level=os.environ.get("TB_LOG_LEVEL", "INFO"),
                        format="%(levelname)s %(name)s: %(message)s", stream=sys.stderr)
    from tbcommon.api import ApiClient

    w = Worker(from_env(os.environ.get("TB_CLOCK")), ApiClient.from_env(), GuardState(),
               os.environ.get("TB_WORKER_ID", f"critic@{socket.gethostname()}"))
    signal.signal(signal.SIGTERM, lambda *_: w.stop.set())
    if args.drain:
        m = w.drain(args.max_minutes)
        print(json.dumps(m), flush=True)  # last line = spark-broker metrics
        return 1 if m["jobs"]["failed"] else 0
    return w.run()


if __name__ == "__main__":
    sys.exit(main())
