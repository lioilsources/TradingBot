from datetime import datetime, timezone

from tbcommon.checkpoint import CheckpointManager
from tbcommon.clock import ManualClock


def test_rotation_keeps_last_five_and_atomic(tmp_path):
    clk = ManualClock(datetime(2026, 1, 1, tzinfo=timezone.utc))
    cm = CheckpointManager(tmp_path, clk, every_s=600, keep=5, suffix="json")
    for i in range(8):
        cm.save_json({"i": i})
    names = sorted(p.name for p in tmp_path.iterdir())
    assert names == [f"ckpt-{n:08d}.json" for n in range(4, 9)]
    assert cm.latest().name == "ckpt-00000008.json"
    assert '"i": 7' in cm.latest().read_text()
    assert not list(tmp_path.glob(".tmp-*"))


def test_due_every_ten_minutes(tmp_path):
    clk = ManualClock(datetime(2026, 1, 1, tzinfo=timezone.utc))
    cm = CheckpointManager(tmp_path, clk)
    assert not cm.due()
    clk.advance(599)
    assert not cm.due()
    clk.advance(1)
    assert cm.due()
    assert cm.maybe_save(lambda p: p.write_bytes(b"x")) is not None
    assert not cm.due()


def test_resume_continues_numbering(tmp_path):
    clk = ManualClock(datetime(2026, 1, 1, tzinfo=timezone.utc))
    CheckpointManager(tmp_path, clk).save(lambda p: p.write_bytes(b"a"))
    cm2 = CheckpointManager(tmp_path, clk)
    assert cm2.save(lambda p: p.write_bytes(b"b")).name == "ckpt-00000002.pt"
