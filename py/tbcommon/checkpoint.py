"""Atomic checkpoints: save at most every `every_s` (default 10 min), keep the last `keep` (5)."""
from __future__ import annotations

import json
import os
import re
from collections.abc import Callable
from datetime import datetime
from pathlib import Path
from typing import Any

from tbcommon.clock import Clock

_NAME = re.compile(r"^ckpt-(\d{8})\.(\w+)$")


class CheckpointManager:
    def __init__(self, directory: str | os.PathLike[str], clock: Clock,
                 every_s: float = 600.0, keep: int = 5, suffix: str = "pt") -> None:
        self.dir = Path(directory)
        self.dir.mkdir(parents=True, exist_ok=True)
        self.clock = clock
        self.every_s = every_s
        self.keep = keep
        self.suffix = suffix
        self._last: datetime | None = None

    def _all(self) -> list[tuple[int, Path]]:
        out = []
        for p in self.dir.iterdir():
            m = _NAME.match(p.name)
            if m and m.group(2) == self.suffix:
                out.append((int(m.group(1)), p))
        return sorted(out)

    def latest(self) -> Path | None:
        items = self._all()
        return items[-1][1] if items else None

    def due(self) -> bool:
        if self._last is None:
            self._last = self.clock.now()  # first period starts at construction / resume
            return False
        return (self.clock.now() - self._last).total_seconds() >= self.every_s

    def save(self, write: Callable[[Path], None]) -> Path:
        """`write(tmp_path)` writes the payload; it is fsynced and renamed into place."""
        items = self._all()
        seq = items[-1][0] + 1 if items else 1
        final = self.dir / f"ckpt-{seq:08d}.{self.suffix}"
        tmp = self.dir / f".tmp-{seq:08d}.{self.suffix}"
        write(tmp)
        with open(tmp, "rb") as f:
            os.fsync(f.fileno())
        os.replace(tmp, final)
        dfd = os.open(self.dir, os.O_RDONLY)
        try:
            os.fsync(dfd)
        finally:
            os.close(dfd)
        for _, old in self._all()[: -self.keep]:
            old.unlink(missing_ok=True)
        self._last = self.clock.now()
        return final

    def save_json(self, obj: Any) -> Path:
        return self.save(lambda p: p.write_text(json.dumps(obj)))

    def maybe_save(self, write: Callable[[Path], None]) -> Path | None:
        return self.save(write) if self.due() else None
