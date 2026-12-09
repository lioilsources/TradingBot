# TradingBot

Výzkumný systém: sbírá zprávy (centrální banky, agentury, japonské a čínské zdroje, GDELT), velkým LLM z nich dělá **kartu dopadu**, z ní a laditelných parametrů θ počítá predikci kurzu (USD/JPY, USD/CNH, onshore fixing CNY, zlato, stříbro, platina, palladium) a po uplynutí horizontu měří, jak moc se spletl. Malý model (Kritik) pak ladí θ, vede žebříček důvěryhodnosti zdrojů a mapu zpoždění zdroj → trh.

**Neobchoduje.** Žádné order API, žádné obchodní tokeny. Výstup je výzkumný nástroj, ne investiční doporučení.

Plán a fáze: [Prompts/00-TRADINGBOT_PLAN.md](Prompts/00-TRADINGBOT_PLAN.md). Stav: [docs/STATUS.md](docs/STATUS.md).

## Architektura

| Služba | Kde | Co dělá |
|---|---|---|
| `fetch-news` | JODA | RSS (podmíněný GET), GDELT, čínské linky 7×24 přes sidecar, plné texty |
| `fetch-prices` | JODA | Dukascopy (pravda pro labely, backfill 2 roky), gold-api, OANDA practice |
| `fetch-calendar` | JODA | seance a svátky, ekonomický kalendář, fixingy (PBoC, SGE; LBMA zatím ne) |
| `orchestrator` | JODA | plánovač jobů, alerty |
| `api` | JODA | REST pro notebook ([docs/API.md](docs/API.md)) |
| `akshare-sidecar` | JODA | čínská data (AKShare) |
| `tb-critic` | notebook | `BASE_PRICE`, `BASE_SENT`, svátky; později Kritik |
| `tb-guard` | notebook | hlídač, heartbeat, zpráva o minulém běhu |

## Spuštění na JODĚ

Go binárky se kompilují na Macu, JODA jen spouští kontejnery (`alpine` s připojeným `bin/`).

1. Na JODĚ v `~/deploy/TradingBot`: `cp .env.example .env` a vyplnit hesla a tokeny (`.env` deploy nepřepisuje).
2. Volitelně ZFS dataset `pool/tradingbot` (vytváří Olin, chce sudo) a `TB_DATA_DIR` na jeho mountpoint.
3. Z Macu v kořeni repa: `TB_DEPLOY_HOST=<ssh alias> go run ./cmd/tb deploy`.
   Orchestrator při startu sám pustí migrace; `fetch-prices` naplánuje backfill 2 let minutových barů.
4. Kontrola na JODĚ: `docker compose run --rm tb status`, `… tb feeds`, `… tb coverage`.

## Notebook

Viz [deploy/notebook/README.md](deploy/notebook/README.md) a [py/README.md](py/README.md): `tb notebook install`, pak `tb doctor notebook`.

## Vývoj

```
sqlc generate
go build ./... && go vet ./... && go test ./...
```

Čas se nikdy nečte přímo (`time.Now`, `datetime.now`), jen přes `Clock`; hlídá to test.
