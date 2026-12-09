from datetime import date, datetime

from baselines.holidays import holiday_rows


class FakeCal:
    weekmask = "1111100"

    def __init__(self, closed: set[date], early: set[date]):
        self.closed, self._early = closed, early

    def sessions_in_range(self, start, end):
        d0, d1 = date.fromisoformat(start), date.fromisoformat(end)
        out, d = [], d0
        while d <= d1:
            if d.weekday() < 5 and d not in self.closed:
                out.append(datetime(d.year, d.month, d.day))
            d = date.fromordinal(d.toordinal() + 1)
        return out

    @property
    def early_closes(self):
        return [datetime(d.year, d.month, d.day) for d in self._early]


def test_closed_weekdays_and_half_days():
    cal = FakeCal({date(2026, 12, 25), date(2027, 1, 1)}, {date(2026, 12, 24)})
    rows = holiday_rows("FX_LONDON", "XLON", cal, [2026, 2027])
    by = {(r["date"], r["kind"]) for r in rows}
    assert ("2026-12-25", "closed") in by and ("2027-01-01", "closed") in by
    assert ("2026-12-24", "half") in by
    assert len(rows) == 3  # weekends are not holidays
    assert all(r["venue"] == "FX_LONDON" for r in rows)
