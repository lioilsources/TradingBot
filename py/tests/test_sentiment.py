import pytest

from baselines.base_sent import article_text, label_indices, sentiment_from_probs, prefilter_scores


def test_score_is_pos_minus_neg_three_class():
    labels = {0: "negative", 1: "neutral", 2: "positive"}
    assert sentiment_from_probs([[0.1, 0.2, 0.7], [0.9, 0.1, 0.0]], labels) == pytest.approx([0.6, -0.9])


def test_five_class_labels():
    labels = {0: "Very Negative", 1: "Negative", 2: "Neutral", 3: "Positive", 4: "Very Positive"}
    assert label_indices(labels) == ([3, 4], [0, 1])
    assert sentiment_from_probs([[0, 0, 0, 0.5, 0.5]], labels) == [1.0]


def test_article_text_and_prefilter_stub():
    assert article_text({"title": " Fed holds ", "lead": None}) == "Fed holds"
    assert article_text({"title": "", "lead": ""}) == ""
    with pytest.raises(NotImplementedError):
        prefilter_scores(["x"], {"USDJPY": "yen"})
