# REST API (`cmd/api`)

Jediná cesta notebooku a workerů k datům (plán kap. 3). Za Cloudflare Tunnel, výchozí port `:8110`.
Autorizace hlavičkou `Authorization: Bearer <token>`: `WORKER_TOKEN` smí `/v1/*` kromě `/v1/admin/*`, `ADMIN_TOKEN` smí vše.
Časy jsou RFC 3339 v UTC. Chyby: `{"error": "..."}` s 4xx/5xx.

| Metoda a cesta | Tělo / dotaz | Odpověď |
|---|---|---|
| `GET /healthz` | — | `200 ok` (bez tokenu) |
| `GET /v1/time` | — | `{"now": "..."}` — pro kontrolu rozjezdu hodin |
| `POST /v1/heartbeat` | `{"host", "payload": {...}, "boot_report": {...}?}` | `204` |
| `POST /v1/jobs/lease` | `{"worker", "kinds": [...], "lease_s"}` | `200` job `{"id","kind","payload","attempts","run_after"}` nebo `204` |
| `POST /v1/jobs/{id}/extend` | `{"worker", "lease_s"}` | `204`, `409` když lease propadl |
| `POST /v1/jobs/{id}/complete` | `{"worker", "result": {...}}` | `204`, `409` |
| `POST /v1/jobs/{id}/fail` | `{"worker", "error"}` | `204`, `409` |
| `GET /v1/articles/sentiment-todo` | `?since=<ts>&limit=<n≤500>` | `[{"id","title","lead","lang"}]` |
| `POST /v1/articles/sentiment` | `{"scores": [{"id", "score"}]}`, score ∈ [−1, 1] | `{"updated": n}` |
| `GET /v1/prices` | `?instrument=&from=&to=&provider=dukascopy` | `text/csv` (gzip podle `Accept-Encoding`): `ts,bid_c,ask_c,mid_c,n_ticks` po minutách, okno max 800 dní, `from` včetně, `to` bez (RFC 3339) |
| `GET /v1/vol-level` | `?instrument=` | `[{"date":"YYYY-MM-DD","level"}]` (prázdné do F2) |
| `POST /v1/artifacts` | multipart: `meta` (JSON `{"run_id","kind","version","metrics","status"}`), `file` | `{"id","sha256"}`; idempotentní na `(run_id, kind, version)` |
| `GET /v1/artifacts/latest` | `?kind=&run_id=live` | meta posledního artefaktu |
| `GET /v1/artifacts/{id}/file` | — | soubor |
| `POST /v1/venue-holidays` | `{"rows": [{"venue","date","kind","note"}]}` | `{"upserted": n}` |
| `GET /v1/venues` | — | `[{"id","tz","kind","exchange_calendar"}]` (kód z `config/venues.yaml`, prázdný = není v knihovně) |
| `GET /v1/admin/status` | — | fronta, poslední heartbeaty, zdraví feedů |

## Druhy jobů (F0)

| kind | Kdo bere | Plánuje | Payload |
|---|---|---|---|
| `train_base_price` | notebook | orchestrator týdně (ne 03:00 UTC) | `{"instruments": [...], "years": 2}` |
| `score_sentiment` | notebook | orchestrator každých 5 min | `{"since": ts}` |
| `holidays_refresh` | notebook | orchestrator 1. 12. a ručně `tb jobs add holidays_refresh` | `{"years": [2026, 2027]}` |
| `dukascopy_backfill` | `fetch-prices` | `fetch-prices -backfill-years 2` při startu (dedup po měsících) | `{"instrument", "from": "YYYY-MM-DD", "to"}`, `to` exkluzivní |

Worker drží lease, každých ≤ lease/3 ho prodlužuje, checkpoint ukládá lokálně každých 10 min a výsledek zapisuje idempotentně.
