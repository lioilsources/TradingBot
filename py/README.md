# TradingBot – Python

Python je jen pro ML/LLM (plán kap. 3). Bot nikdy neobchoduje.

| Balík | Co dělá |
|---|---|
| `tbcommon/` | `Clock` (live/replay/sim), klient REST API (`docs/API.md`), lease, `sd_notify`, checkpointy, příznaky z `tb-guard` |
| `critic/worker.py` | `tb-critic`: hlavní smyčka na notebooku (joby `train_base_price`, `score_sentiment`, `holidays_refresh`) |
| `baselines/` | `BASE_PRICE`, `BASE_SENT`, svátky burz z `exchange_calendars` |
| `akshare_sidecar/` | FastAPI na `:8111` (Docker na JODA): čínské zpravodajské linky a SGE |

Systémový čas se čte jen v `tbcommon/clock.py`; hlídá to `internal/clock/guard_test.go`.

## Instalace na notebooku (Linux Mint, NVIDIA)

```sh
cd py
uv sync --extra worker          # torch z indexu PyTorch cu126 (viz pyproject.toml)
uv run python -c "import torch; print(torch.cuda.is_available())"
```

Proměnné prostředí (systemd drop-in, ne do gitu): `TB_API_URL`, `WORKER_TOKEN`, volitelně
`TB_DATA_DIR` (data, checkpointy, artefakty; výchozí `run/data`), `TB_STATE_DIR` (příznaky
`pause`/`stop` z `tb-guard`, výchozí `/run/tradingbot`), `TB_WORKER_ID`, `TB_GIT_SHA`.
Ladění `BASE_PRICE`: `TB_BP_BATCH`, `TB_BP_STRIDE`, `TB_BP_STEPS_FIRST`, `TB_BP_STEPS_FOLD`.

## Spuštění workeru

```sh
uv run python -m critic.worker   # systemd: tb-critic.service, Type=notify, WatchdogSec=120
```

Na baterii pod 20 % (`/run/tradingbot/stop`) uloží checkpoint a skončí s kódem 0; po restartu
nebere joby, dokud příznak nezmizí. Při přehřátí GPU (`pause`) čeká mezi dávkami.

## Sidecar

```sh
docker build -f akshare_sidecar/Dockerfile -t akshare-sidecar .
docker run -p 8111:8111 akshare-sidecar
curl localhost:8111/news/stock_news_global_cls
```

## Testy

Jen čistá logika, bez sítě a bez torch:

```sh
uv sync --extra test && uv run pytest
```
