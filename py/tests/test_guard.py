import threading
from datetime import datetime, timezone

import pytest

from tbcommon.clock import ManualClock
from tbcommon.guard_state import GuardState, GuardStop


def test_flags_and_env_override(tmp_path, monkeypatch):
    monkeypatch.setenv("TB_STATE_DIR", str(tmp_path))
    g = GuardState()
    assert g.dir == tmp_path and not g.paused() and not g.stop_requested()
    (tmp_path / "pause").touch()
    assert g.paused()
    (tmp_path / "stop").touch()
    assert g.stop_requested()


def test_gate_stop_saves_checkpoint_and_raises(tmp_path):
    g = GuardState(tmp_path)
    (tmp_path / "stop").touch()
    saved = []
    with pytest.raises(GuardStop):
        g.checkpoint_gate(ManualClock(datetime(2026, 1, 1, tzinfo=timezone.utc)), on_stop=lambda: saved.append(1))
    assert saved == [1]


def test_gate_blocks_while_paused_and_ticks(tmp_path):
    g = GuardState(tmp_path)
    clk = ManualClock(datetime(2026, 1, 1, tzinfo=timezone.utc))
    (tmp_path / "pause").touch()
    ticks: list[int] = []
    done = threading.Event()
    th = threading.Thread(target=lambda: (g.checkpoint_gate(clk, tick=lambda: ticks.append(1), poll_s=30), done.set()))
    th.start()
    clk.advance(30)
    assert not done.wait(0.2)
    (tmp_path / "pause").unlink()
    for _ in range(50):
        clk.advance(30)
        if done.wait(0.05):
            break
    th.join(2)
    assert done.is_set() and len(ticks) >= 1


def test_gate_passes_when_no_flags(tmp_path):
    GuardState(tmp_path).checkpoint_gate(ManualClock(datetime(2026, 1, 1, tzinfo=timezone.utc)))
