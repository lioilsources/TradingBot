"""Thin client for the Go REST API (docs/API.md). Bearer WORKER_TOKEN, base URL TB_API_URL."""
from __future__ import annotations

import json
import os
from dataclasses import dataclass
from datetime import datetime
from typing import Any

import requests


class ApiError(RuntimeError):
    def __init__(self, status: int, message: str) -> None:
        super().__init__(f"api {status}: {message}")
        self.status = status


class LeaseLost(ApiError):
    """409 on extend/complete/fail: the lease expired and the job may belong to someone else."""


@dataclass(frozen=True)
class Job:
    id: int
    kind: str
    payload: dict[str, Any]
    attempts: int
    run_after: str


def iso(t: datetime) -> str:
    return t.isoformat().replace("+00:00", "Z")


class ApiClient:
    def __init__(self, base_url: str, token: str, timeout_s: float = 60.0,
                 session: requests.Session | None = None) -> None:
        self.base = base_url.rstrip("/")
        self.s = session or requests.Session()
        self.s.headers["Authorization"] = f"Bearer {token}"
        self.timeout = timeout_s

    @classmethod
    def from_env(cls) -> ApiClient:
        url = os.environ.get("TB_API_URL", "http://localhost:8110")
        token = os.environ.get("WORKER_TOKEN")
        if not token:
            raise RuntimeError("WORKER_TOKEN is not set")
        return cls(url, token)

    def _req(self, method: str, path: str, **kw: Any) -> requests.Response:
        r = self.s.request(method, self.base + path, timeout=kw.pop("timeout", self.timeout), **kw)
        if r.status_code >= 400:
            try:
                msg = r.json().get("error", r.text)
            except ValueError:
                msg = r.text
            exc = LeaseLost if r.status_code == 409 else ApiError
            raise exc(r.status_code, msg)
        return r

    # --- jobs ---
    def lease(self, worker: str, kinds: list[str], lease_s: int) -> Job | None:
        r = self._req("POST", "/v1/jobs/lease", json={"worker": worker, "kinds": kinds, "lease_s": lease_s})
        if r.status_code == 204 or not r.content:
            return None
        d = r.json()
        return Job(int(d["id"]), d["kind"], d.get("payload") or {}, int(d.get("attempts", 0)), d.get("run_after", ""))

    def extend(self, job_id: int, worker: str, lease_s: int) -> None:
        self._req("POST", f"/v1/jobs/{job_id}/extend", json={"worker": worker, "lease_s": lease_s})

    def complete(self, job_id: int, worker: str, result: dict[str, Any]) -> None:
        self._req("POST", f"/v1/jobs/{job_id}/complete", json={"worker": worker, "result": result})

    def fail(self, job_id: int, worker: str, error: str) -> None:
        self._req("POST", f"/v1/jobs/{job_id}/fail", json={"worker": worker, "error": error[:2000]})

    # --- sentiment ---
    def sentiment_todo(self, since: datetime, limit: int = 500) -> list[dict[str, Any]]:
        r = self._req("GET", "/v1/articles/sentiment-todo", params={"since": iso(since), "limit": min(limit, 500)})
        return r.json() or []

    def post_sentiment(self, scores: list[tuple[int, float]]) -> int:
        body = {"scores": [{"id": i, "score": max(-1.0, min(1.0, float(s)))} for i, s in scores]}
        return int(self._req("POST", "/v1/articles/sentiment", json=body).json().get("updated", 0))

    # --- prices ---
    def prices_csv(self, instrument: str, start: datetime, end: datetime, provider: str = "dukascopy") -> str:
        r = self._req("GET", "/v1/prices", timeout=300,
                      params={"instrument": instrument, "from": iso(start), "to": iso(end), "provider": provider},
                      headers={"Accept-Encoding": "gzip"})
        return r.text

    def vol_level(self, instrument: str) -> list[dict[str, Any]]:
        return self._req("GET", "/v1/vol-level", params={"instrument": instrument}).json() or []

    # --- artifacts ---
    def upload_artifact(self, path: str, run_id: str, kind: str, version: str,
                        metrics: dict[str, Any], status: str = "shadow") -> dict[str, Any]:
        meta = {"run_id": run_id, "kind": kind, "version": version, "metrics": metrics, "status": status}
        with open(path, "rb") as f:
            files = {"meta": (None, json.dumps(meta), "application/json"),
                     "file": (os.path.basename(path), f, "application/octet-stream")}
            return self._req("POST", "/v1/artifacts", files=files, timeout=600).json()

    # --- venues ---
    def venues(self) -> list[dict[str, Any]]:
        return self._req("GET", "/v1/venues").json() or []

    def post_venue_holidays(self, rows: list[dict[str, str]]) -> int:
        return int(self._req("POST", "/v1/venue-holidays", json={"rows": rows}).json().get("upserted", 0))
