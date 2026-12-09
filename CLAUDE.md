# TradingBot

## Účel
Výzkumný nástroj: zprávy → karta dopadu (LLM na Sparku) → predikce kurzu USD/JPY, USD/CNH a drahých kovů → měření chyby → ladění. **Neobchoduje**, žádné order API, OANDA jen practice.

## Build a test
```
sqlc generate                       # po změně queries/ nebo migrations/
go build ./... && go vet ./... && go test ./...
GOOS=linux go build ./cmd/tb ./cmd/tb-guard
cd py && uv run pytest              # Python (notebook)
```
Gate před pushem: všechny tři řádky výše.

## Mapa
- `Prompts/00-TRADINGBOT_PLAN.md` — závazný plán v3 (fáze F0–F7); neměnit, přírůstky jako nové `TRADINGBOT_<TÉMA>_PLAN.md`.
- `cmd/` — Go služby (`api`, `orchestrator`, `fetch-*`), CLI `tb`, hlídač `tb-guard`.
- `internal/` — `clock`, `store` (+ sqlc `store/db`), `queue`, `api`, `providers`, `feeds`, `sessions`, `schedule`, `alerts`, `notebook`.
- `migrations/`, `queries/` — golang-migrate a sqlc.
- `py/` — notebook worker (`critic`, `baselines`), `akshare_sidecar`, `tbcommon`.
- `config/` — zdroje, instrumenty, trhy, svátky.
- `deploy/` — compose pro JODU, `deploy/notebook/` systemd pro notebook.
- `docs/` — `DECISIONS.md` (OVĚŘIT a rozhodnutí), `API.md`, `STATUS.md` (stav fází).

## Invarianty
- Čas jen přes `Clock` (`internal/clock`, `py/tbcommon/clock.py`); test `TestNoDirectWallClock` hlídá `time.Now` / `datetime.now`. Výjimka řádkem `clock:allow`.
- Každý odvozený řádek nese `run_id`; replay a simulace nikdy nepíšou do `live`.
- Labely jen z Dukascopy. Predikce smí použít jen verze platné v `t_ref`.
- Notebook jen trénuje a mluví jen s `api`; pipeline na něm nestojí.
- Žádné bash skripty; provoz přes `tb` a `docker compose`.
- Repo bude veřejné: žádné LAN IP, hostnamy, tokeny; hodnoty do `.env`.
- Nasazenou migraci needituj, přidej novou. Generovaný kód (`internal/store/db`) ručně neměň.

## Kam dál
`docs/STATUS.md` (co je hotové a co čeká na akceptaci), `docs/DECISIONS.md`, `docs/API.md`, `deploy/notebook/README.md`.
