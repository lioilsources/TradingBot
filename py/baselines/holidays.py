"""holidays_refresh job: venue_holidays from exchange_calendars (plan ch. 4).

For every venue from GET /v1/venues that carries an `exchange_calendar` code, weekdays of
the calendar's weekmask that are not sessions -> `closed`, early closes -> `half`.
Manual corrections (config/holidays_override.yaml) are applied by the Go side, not here.
"""
from __future__ import annotations

import logging
from datetime import date, timedelta
from typing import Any, Protocol

from tbcommon.jobctx import JobCtx

log = logging.getLogger(__name__)


class CalendarLike(Protocol):
    weekmask: str  # e.g. "1111100", Monday first

    def sessions_in_range(self, start: Any, end: Any) -> Any: ...

    @property
    def early_closes(self) -> Any: ...


def _day(d: Any) -> date:
    return d.date() if hasattr(d, "date") and callable(d.date) else d


def holiday_rows(venue: str, code: str, cal: CalendarLike, years: list[int]) -> list[dict[str, str]]:
    start, end = date(min(years), 1, 1), date(max(years), 12, 31)
    # exchange_calendars rejects range bounds outside [first_session, last_session]
    lo = max(start, _day(getattr(cal, "first_session", start)))
    hi = min(end, _day(getattr(cal, "last_session", end)))
    sessions = {_day(d) for d in cal.sessions_in_range(lo.isoformat(), hi.isoformat())}
    early = {_day(d) for d in cal.early_closes}
    mask = cal.weekmask
    rows = []
    d = start
    while d <= end:
        if d.year in years:
            if mask[d.weekday()] == "1" and d not in sessions:
                rows.append({"venue": venue, "date": d.isoformat(), "kind": "closed", "note": f"{code} holiday"})
            elif d in sessions and d in early:
                rows.append({"venue": venue, "date": d.isoformat(), "kind": "half", "note": f"{code} early close"})
        d += timedelta(days=1)
    return rows


def run(ctx: JobCtx, payload: dict[str, Any]) -> dict[str, Any]:
    import exchange_calendars as xcals

    years = [int(y) for y in payload.get("years") or [ctx.clock.now().year, ctx.clock.now().year + 1]]
    rows: list[dict[str, str]] = []
    skipped: list[str] = []
    for v in ctx.api.venues():
        code = v.get("exchange_calendar")
        vid = v.get("id") or v.get("venue")
        if not code or not vid:
            continue
        for y in years:  # per year: some calendars only record holidays up to a given year
            try:
                cal = xcals.get_calendar(code, start=f"{y - 1}-12-01", end=f"{y}-12-31")
            except Exception as e:  # unknown code or year beyond recorded holidays
                log.warning("holidays: %s (%s) %s skipped: %s", vid, code, y, e)
                skipped.append(f"{vid}:{code}:{y}")
                continue
            rows.extend(holiday_rows(vid, code, cal, [y]))
        ctx.between_batches()
    n = ctx.api.post_venue_holidays(rows) if rows else 0
    return {"upserted": n, "rows": len(rows), "years": years, "skipped": skipped}
