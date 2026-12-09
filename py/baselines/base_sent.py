"""BASE_SENT (plan ch. 11): article tone from a small multilingual encoder.

Model: cardiffnlp/twitter-xlm-roberta-base-sentiment (XLM-R base, ~278 M params, labels
negative/neutral/positive). XLM-R was pre-trained on 100 languages incl. EN/JA/ZH; the
sentiment head was fine-tuned on short multilingual texts (tweets), which are close to headlines.
Revision is pinned for reproducibility; override with TB_SENT_MODEL / TB_SENT_REVISION.
Score = p_pos - p_neg in [-1, 1] on "title\\nlead" (max 256 tokens). fp16 on CUDA fits 4 GB.
"""
from __future__ import annotations

import logging
import os
from collections.abc import Sequence
from datetime import datetime, timedelta
from typing import Any

from tbcommon.jobctx import JobCtx

log = logging.getLogger(__name__)

MODEL_ID = os.environ.get("TB_SENT_MODEL", "cardiffnlp/twitter-xlm-roberta-base-sentiment")
MODEL_REV = os.environ.get("TB_SENT_REVISION", "f2f1202b1bdeb07342385c3f807f9c07cd8f5cf8")
MAX_LEN = 256
BATCH = int(os.environ.get("TB_SENT_BATCH", "32"))
VERSION = f"{MODEL_ID}@{MODEL_REV[:8]}"


def label_indices(id2label: dict[int, str]) -> tuple[list[int], list[int]]:
    """Indices of positive / negative labels (handles 3- and 5-class heads)."""
    pos = [i for i, l in id2label.items() if "pos" in l.lower()]
    neg = [i for i, l in id2label.items() if "neg" in l.lower()]
    if not pos or not neg:
        raise ValueError(f"cannot find positive/negative labels in {id2label}")
    return pos, neg


def sentiment_from_probs(probs: Sequence[Sequence[float]], id2label: dict[int, str]) -> list[float]:
    pos, neg = label_indices(id2label)
    out = []
    for p in probs:
        s = sum(p[i] for i in pos) - sum(p[i] for i in neg)
        out.append(max(-1.0, min(1.0, float(s))))
    return out


def article_text(a: dict[str, Any]) -> str:
    return "\n".join(x.strip() for x in (a.get("title") or "", a.get("lead") or "") if x and x.strip())


class Scorer:
    def __init__(self) -> None:
        import torch
        from transformers import AutoModelForSequenceClassification, AutoTokenizer

        self.torch = torch
        self.dev = torch.device("cuda" if torch.cuda.is_available() else "cpu")
        self.tok = AutoTokenizer.from_pretrained(MODEL_ID, revision=MODEL_REV)
        dtype = torch.float16 if self.dev.type == "cuda" else torch.float32
        self.model = AutoModelForSequenceClassification.from_pretrained(
            MODEL_ID, revision=MODEL_REV, dtype=dtype).to(self.dev).eval()
        self.id2label = {int(k): v for k, v in self.model.config.id2label.items()}

    def score(self, texts: list[str]) -> list[float]:
        torch = self.torch
        with torch.inference_mode():
            enc = self.tok(texts, truncation=True, max_length=MAX_LEN, padding=True,
                           return_tensors="pt").to(self.dev)
            probs = torch.softmax(self.model(**enc).logits.float(), dim=-1).cpu().tolist()
        return sentiment_from_probs(probs, self.id2label)


_scorer: Scorer | None = None


def get_scorer() -> Scorer:
    global _scorer
    if _scorer is None:
        _scorer = Scorer()
    return _scorer


def run_scoring(ctx: JobCtx, since: datetime | None = None, max_batches: int = 1000) -> dict[str, Any]:
    """Drain GET /v1/articles/sentiment-todo -> POST /v1/articles/sentiment."""
    since = since or ctx.clock.now() - timedelta(days=int(os.environ.get("TB_SENT_LOOKBACK_DAYS", "30")))
    seen: set[int] = set()
    n = 0
    for _ in range(max_batches):
        todo = ctx.api.sentiment_todo(since, 500)
        todo = [a for a in todo if int(a["id"]) not in seen]
        if not todo:
            break
        sc = get_scorer()
        for k in range(0, len(todo), BATCH):
            chunk = todo[k:k + BATCH]
            texts = [article_text(a) for a in chunk]
            idx = [i for i, t in enumerate(texts) if t]
            scores = [0.0] * len(chunk)  # empty title+lead -> neutral 0
            if idx:
                for i, s in zip(idx, sc.score([texts[i] for i in idx])):
                    scores[i] = s
            n += ctx.api.post_sentiment([(int(a["id"]), s) for a, s in zip(chunk, scores)])
            seen.update(int(a["id"]) for a in chunk)
            ctx.between_batches()
    return {"scored": n, "model": VERSION}


def prefilter_scores(texts: Sequence[str], instrument_topics: dict[str, str]) -> list[dict[str, float]]:
    """Zero-shot prefilter hook (F1): similarity of each article with a short topic
    description per instrument -> prefilter_score per instrument.

    TODO(F1): implement with the same encoder (mean-pooled embeddings + cosine, or an
    NLI zero-shot head), calibrate against Analyst relevance >= 0.3.
    """
    raise NotImplementedError("prefilter is an F1 feature")
