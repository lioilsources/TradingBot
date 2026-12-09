# TRADINGBOT_PLAN.md

**Trading Bot (pracovní název)** — zprávy → odhad dopadu na cenu → měření chyby → ladění. **Neobchoduje.**

- Stav: návrh v3 · 2026-12-08 (v2: notebook pracuje od F0; ověření na minulosti simulací a replayem, kap. 16; fáze F3 rozdělena na F3a–F3c · v3: nepřetržitý provoz notebooku s hlídači a obnovou, kap. 18)
- Určeno pro: Opus, implementace po fázích F0–F7 (kap. 17)
- Přírůstky: tento soubor po schválení neměň. Změny piš jako nové soubory `TRADINGBOT_<TÉMA>_PLAN.md`, rozhodnutí během implementace do `docs/DECISIONS.md`.
- **OVĚŘIT** = údaj, který si při implementaci ověř u primárního zdroje a výsledek zapiš do `docs/DECISIONS.md`. Nic nedomýšlej; kde něco chybí, platí výchozí hodnota z kap. 20.
- Využití Sparku (alias modelu, broker, priorita) si vyžádej od Director session.

---

## 1. Cíl a ne-cíle

**Cíl.** Systém, který:

1. sbírá zprávy z vybraných zdrojů (s přesnými časy a původem),
2. velkým LLM na Sparku převádí každý relevantní článek na strukturovanou **kartu dopadu** (směr, síla, horizont, překvapení…),
3. z karty a sady laditelných parametrů **θ** počítá predikci kurzu/ceny,
4. po uplynutí horizontu porovná predikci s reálnou cenou a spočítá, **jak moc a v čem** se spletl,
5. malým modelem (Kritik) ladí θ, vede **žebříček důvěryhodnosti zdrojů** a **mapu zpoždění zdroj → trh**,
6. pomaleji ladí i samotný velký model (prompt, paměť analogií, nakonec LoRA).

**Rozsah v1:** USD/JPY, USD/CNH (+ onshore USD/CNY fixing), zlato, stříbro, platina, palladium.

**Ne-cíle:** reálné obchodování a jakékoli order API; reakce v sekundách (HFT); akcie a krypto; placené terminály. Výstup je výzkumný nástroj, ne investiční doporučení.

## 2. Korekce zadání (čti před implementací)

**K1 — kdo co ladí.** Model na 4GB kartě nemůže přímo fine-tunovat váhy velkého LLM. Role jsou proto:

- **Analytik** (velký LLM, Spark) vydá *surovou kartu dopadu*.
- **Predikce = f(karta; θ)**. θ jsou „tunicí parametry velkého modelu" ze zadání: žijí mimo váhy LLM, jsou čitelné a verzované.
- **Kritik** (malý model, notebook) měří chybu, ladí θ a vyrábí trénovací signál.
- Váhy LLM se mění až v pomalé smyčce (LoRA na Sparku), s branou proti zhoršení.

**K2 — kde je reálná šance.** Na plánovaná makrodata trh zareaguje během minut; naše zdroje mají latenci minuty až desítky minut. Okamžitou reakci nepředpovídáme. Cílíme na: horizonty 15 min – 3 dny, neplánované zprávy, zprávy mimo obchodní hodiny lokálního trhu, lokální jazykové zdroje (JA/ZH) před anglickým pokrytím, pomalý dojezd (drift).

**K3 — důvěra se zaslouží.** Startovní θ dává predikci „žádný pohyb" (= baseline). Systém se od baseline odchýlí jen tam, kde to data potvrdí.

**K4 — sbírej hned, modeluj později.** Živá data (časy publikace, čínské zpravodajské linky, fixingy) nejdou zpětně rekonstruovat. F0 proto sbírá vše, i co se použije až v F5.

**K5 — nejdřív minulost, pak budoucnost.** Než se začne ladit naživo, projde pipeline dvěma zkouškami (kap. 16): syntetickým světem se známou pravdou (umí Kritik najít signál, který tam je, a nenajít žádný, kde není?) a replayem nedávné minulosti se simulovanými hodinami. Minulost ale ověří jen mechaniku a dá první odhad; důkazem zůstává běh vpřed.

**K6 — notebook pracuje od F0.** Nečeká na Kritika: od prvního dne trénuje a počítá baseline modely (kap. 11) a v F3a pouští simulace.

## 3. Architektura

```
 zdroje zpráv (RSS/web/API)   GDELT      ceny (Dukascopy/OANDA/gold-api/AKShare)   kalendáře
          │                     │                        │                             │
     fetch-news (Go) ───────────┘                fetch-prices (Go)             fetch-calendar (Go)
          └──────────────┬──────────────────────────────┴─────────────────────────────┘
                         ▼
              Postgres + pgvector (JODA)  ◄──► api (Go, REST)  ◄──► Grafana
                         ▲
                 orchestrator (Go): fronta jobů, plánovač, resolver outcome
          ┌──────────────┼──────────────────────┬───────────────────────────┐
   embed-worker (Py)  analyst-worker (Py)   critic-infer (Py, JODA)   critic-train (Py, notebook 4 GB)
      │ Spark            │ LiteLLM → vLLM (Spark)                          lora-train (Py, Spark, F6)
```

| Služba | Jazyk | Kde běží | Úloha |
|---|---|---|---|
| `fetch-news` | Go | JODA | polling feedů, GDELT, stažení plného textu |
| `fetch-prices` | Go | JODA | adaptéry `PriceProvider`, minutové bary, fixingy |
| `fetch-calendar` | Go | JODA | seance a svátky burz, ekonomický kalendář |
| `orchestrator` | Go | JODA | fronta v Postgresu (`FOR UPDATE SKIP LOCKED`), plánovač, výpočet outcome |
| `api` | Go | JODA | REST pro workery a dashboard; za Cloudflare Tunnel s tokenem |
| `embed-worker` | Python | Spark | embeddingy pro deduplikaci, clustery, analogie (musí běžet stále) |
| `analyst-worker` | Python | JODA | staví kontext, volá LLM přes LiteLLM alias `analyst`, ukládá karty |
| `critic-infer` | Python | JODA (CPU) | při vzniku predikce aplikuje poslední snapshot θ a modelu M1 |
| `critic-train` | Python | notebook 4 GB | od F0 baseline modely (`BASE_PRICE`, `BASE_SENT`, prefilter), od F3a simulace a trénink M0/M1/M2, Optuna, hinty; smí být offline |
| `akshare-sidecar` | Python | JODA | čínská data: SGE/SHFE, zpravodajské linky |
| `lora-train` | Python | Spark | F6, přes Spark broker |

Pravidla:

- Notebook jen **trénuje**. Inference malého modelu běží na JODA z posledního snapshotu, takže výpadek notebooku predikce nezastaví.
- Notebook mluví jen s `api` (pull úloh, push artefaktů). Funguje po LAN i přes tunel.
- Stack: Go + `sqlc` + `golang-migrate` + Postgres; Python jen pro LLM/ML; žádné bash skripty (operace přes Go CLI `cmd/tb` a `docker compose`).
- Všechny časy v DB v UTC. NTP na JODA je podmínka.
- **Hodiny.** Kód pipeline nikdy nečte systémový čas přímo, jen přes rozhraní `Clock` (Go i Python) s režimy `live | replay | sim`. Zaveď to v F0; dodatečně je to drahé. Test v CI hlídá, že se `time.Now()` / `datetime.now()` nevolá mimo implementaci `Clock`.
- **Běhy.** Každý odvozený řádek (karty, predikce, outcome, scorecardy, θ, statistiky, experimenty) nese `run_id`. Živý provoz má `run_id = 'live'`; replay a simulace mají vlastní a do živých statistik nikdy nepíšou.
- Žádný token nesmí mít obchodní oprávnění (OANDA pouze practice).

## 4. Instrumenty, trhy, seance

**Instrumenty (`config/instruments.yaml`):**

| id | Popis | Kótace (směr „up") |
|---|---|---|
| `USDJPY` | dolar / jen | dolar sílí, jen slábne |
| `USDCNH` | dolar / offshore juan (24/5) | dolar sílí, juan slábne |
| `USDCNY_FIX`, `USDCNY_CLOSE` | onshore: denní fixing a oficiální close | dtto, denní body |
| `XAUUSD`, `XAGUSD`, `XPTUSD`, `XPDUSD` | spot zlato, stříbro, platina, palladium | kov zdražuje v USD |
| odvozené (F5) | `XAUJPY`, `SGE_PREMIUM`, `CNH_CNY_SPREAD` | viz kap. 13 |

**Trhy / místa reakce (`config/venues.yaml`).** FX je OTC, „burzou" je tam seance. Hodiny ukládej v lokálním čase + IANA zóně (kvůli letnímu času).

| venue | Co | Zóna | Hodiny (lokální) | Fixing / aukce |
|---|---|---|---|---|
| `FX_TOKYO` | seance FX | Asia/Tokyo | 09:00–15:00 (konvence) | tokijský fix 09:55 |
| `FX_LONDON` | seance FX + OTC kovy | Europe/London | 08:00–17:00 (konvence) | WMR fix 16:00 |
| `FX_NEWYORK` | seance FX | America/New_York | 08:00–17:00 (konvence) | — |
| `CFETS` | onshore CNY | Asia/Shanghai | 09:30–03:00 (+1 den) | fixing PBoC 09:15, close 16:30, pásmo ±2 % |
| `LBMA` | londýnské benchmarky | Europe/London | — | zlato 10:30 a 15:00; stříbro 12:00; Pt/Pd 09:45 a 14:00 |
| `COMEX` | futures GC/SI (+ NYMEX PL/PA) | America/New_York | ne 18:00 – pá 17:00, denní pauza 17:00–18:00 | — |
| `SGE` | Au99.99, Au(T+D), Ag(T+D) | Asia/Shanghai | 09:00–11:30, 13:30–15:30, noční 20:00–02:30; před svátky bez noční seance — **OVĚŘIT** na sge.com.cn | benchmark 10:15 a 14:15 (CNY/g) |
| `SHFE` | futures AU/AG | Asia/Shanghai | **OVĚŘIT** | — |
| `OSE` | zlato JPY/g (JPX, dříve TOCOM) | Asia/Tokyo | **OVĚŘIT** | — |
| `MCX` | zlato INR | Asia/Kolkata | 09:00–23:30 — **OVĚŘIT** | — |

Svátky: jednou ročně naplň `venue_holidays` Python úlohou z knihovny `exchange_calendars` (kódy XSHG, XTKS, XLON, CMES… — **OVĚŘIT** dostupné kalendáře) + ruční korekce v `config/holidays_override.yaml` (čínský Nový rok, Zlatý týden, japonské svátky).

**Tržní čas.** Pro 24h instrumenty (`USDJPY`, `USDCNH`, spot kovy) běží hodiny nepřetržitě od neděle ~22:00 UTC do pátku ~22:00 UTC a přes víkend stojí (přesné hranice vezmi z dat poskytovatele). Pro `SGE`, `CFETS`, `SHFE`, `OSE` běží hodiny jen během seancí.

## 5. Datové zdroje

### 5.1 Zprávy

| Tier | Zdroje | Poll | Poznámka |
|---|---|---|---|
| **A — primární, oficiální** | Fed (RSS: tiskové zprávy, měnová politika, projevy — `federalreserve.gov/feeds`), BoJ (`boj.or.jp/en/rss/whatsnew.xml` + japonská verze), japonské ministerstvo financí (tiskovky, intervence), PBoC (`pbc.gov.cn`, čínsky dřív než anglicky), SAFE, CFETS/chinamoney (fixing), NBS, BLS/BEA, US Treasury, BIS (projevy centrálních bankéřů), oznámení CME (marže), SGE, LBMA, World Gold Council (nákupy centrálních bank, toky ETF), CFTC COT (týdně) | 30–60 s | nejvyšší originalita; často jen v lokálním jazyce |
| **B — rychlý komentář** | investingLive (dříve ForexLive), FXStreet, Kitco News, Mining.com, FinancialJuice, Newsquawk (volné titulky); Japonsko: NHK, Nikkei (titulky), Jiji, Kyodo, Japan Times; Čína: Xinhua, China Daily, SCMP, Yicai, Caixin (titulky); čínské linky 7×24 přes AKShare (`stock_info_global_sina`, `stock_info_global_cls`, `stock_info_global_em` — **OVĚŘIT** aktuální názvy funkcí) | 30–120 s | u placených webů ukládej jen titulek + perex |
| **C — šířka** | GDELT DOC 2.0 (`api.gdeltproject.org/api/v2/doc/doc`): zdarma, bez klíče, aktualizace po 15 min, 65 jazyků, filtr `sourcecountry`/`sourcelang`, max 250 článků na dotaz, okno ~3 měsíce, doporučeno ≤ 1 dotaz / 5 s | 15 min | zpoždění 15–30 min za originálem → objevování nových zdrojů, časová osa clusterů, backfill; ne pro rychlost |
| **D — API s klíčem (volitelné)** | Finnhub (free 60 volání/min; obecné a forex zprávy), Marketaux (free 100 dotazů/den, tagy entit vč. forexu), Alpha Vantage NEWS_SENTIMENT (25 dotazů/den — jen namátkově) | dle limitu | doplněk, ne základ |
| **Placený upgrade (ne v1)** | real-time squawk (Newsquawk, FinancialJuice Pro), Benzinga, agenturní feedy | — | první věc ke koupi, pokud se ukáže, že brzdí latence |

GDELT dotazy (6 témat, každý v EN/JA/ZH): jen, juan, zlato, stříbro/platina/palladium, centrální banky (Fed, BoJ, PBoC), měnové intervence.

`config/sources.yaml` naplň v F0 nejméně 40 zdroji z tierů A a B; u každého ověř funkční URL feedu a vyplň: `name, url, kind, country, city, tz, lang, tier, poll_interval_s, paywalled, license_note`.

### 5.2 Ceny

| Účel | Zdroj | Poznámka |
|---|---|---|
| Historie a labely (tick/1m) | **Dukascopy datafeed** | zdarma; `usdjpy`, `usdcnh`, `xauusd`, `xagusd`, platina/palladium jako `XPT.CMD/USD`, `XPD.CMD/USD` (**OVĚŘIT** v datafeedu); aktuální hodina není dostupná → zpoždění ~1 h; formát `.bi5` (Go: `go-duka` nebo vlastní parser) |
| Živý stream | **OANDA v20 practice** (`stream-fxpractice.oanda.com`, svíčky od 2005) | zdarma s demo účtem. **OVĚŘIT**, zda jde založit pro CZ rezidenta — dokumentace vylučuje divize OANDA Global Markets a OANDA TMS Brokers. Instrumenty `USD_JPY`, `USD_CNH`, `XAU_USD`, `XAG_USD`, `XPT_USD`, `XPD_USD` |
| Živé kovy (fallback) | **gold-api.com** | `GET /price/XAU` (i XAG, XPT, XPD) bez klíče; historie 10 dotazů/h s klíčem |
| Živé FX (fallback) | **Twelve Data Basic** | 8 kreditů/min, 800/den → 2 páry po 4 min; plán Grow (29 USD/měs.) pro 1min |
| Šanghaj | AKShare: `spot_quotations_sge`, `spot_hist_sge`, `spot_golden_benchmark_sge`; denní reporty `sge.com.cn`; SHFE futures | přes `akshare-sidecar` |
| Onshore CNY | `chinamoney.com.cn` (centrální parita 09:15, referenční kurzy) | denní body do `fixings` |
| LBMA benchmarky | web LBMA / metals.dev (free 100 dotazů/měs.) | licencováno, jen interní použití |
| Víkendová proxy zlata | PAXG / XAUT na krypto burzách (veřejný WebSocket) | volitelné; signál pro pondělní gap |
| Makro stav | FRED API (výnosy, VIX, denně); přes OANDA i intradenní CFD na dluhopisy a indexy | vstupy pro M1 |

Pořadí adaptérů: `dukascopy` (vždy; zdroj pravdy pro labely) → `oanda` (když je token) → `goldapi` + `twelvedata` (když OANDA není). Tabulka `price_bars` má v klíči `provider`; labely se vždy počítají z Dukascopy.

### 5.3 Kalendáře

- Seance a svátky: kap. 4.
- Ekonomický kalendář: týdenní JSON ForexFactory (`nfs.faireconomy.media/ff_calendar_thisweek.json` — **OVĚŘIT** URL; obsahuje forecast a previous, **ne** actual). Skutečnou hodnotu vytěží Analytik z prvního článku o zveřejnění; u amerických řad ji druhý den zkontroluj proti FRED API. Finnhub kalendář je jen v placeném tarifu; Trading Economics API je placené.

## 6. Datový model (Postgres, migrace `golang-migrate`)

```
sources(id, name, url, kind, country, city, tz, lang, tier, poll_interval_s,
        paywalled, license_note, enabled, discovered_via, group_key)
        -- kind: official|agency|newspaper|market_commentary|squawk|aggregator|blog
        -- group_key = region × lang × kind

articles(id, source_id, url, url_hash UNIQUE, title, lead, body, lang,
         published_at, published_precision, first_seen_at, fetched_at, fetch_method,
         gdelt_seendate, content_hash, embedding vector, cluster_id, cluster_rank,
         prefilter_score, sent_score, status, origin, contaminated bool)
        -- published_precision: s|min|date|unknown ; origin: live|backfill

runs(id, kind, clock_start, clock_end, model_alias, model_cutoff_date, config jsonb,
     seed, split, holdout_looks, notes, created_at)
        -- kind: live|replay|sim ; split: dev|holdout|NULL
        -- sloupec run_id mají: impact_cards, predictions, outcomes, scorecards, theta_snapshots,
        --   source_stats, latency_stats, analogues, model_artifacts, experiments

event_clusters(id, first_article_id, first_published_at, first_seen_at, centroid vector,
               n_articles, n_sources, langs text[], event_type)

price_bars(instrument, ts, provider, bid_o, bid_h, bid_l, bid_c, ask_o, ask_h, ask_l, ask_c,
           mid_c, spread, n_ticks, PRIMARY KEY(instrument, ts, provider))
fixings(venue, instrument, date, slot, ts, value, currency, unit)   -- slot: AM|PM|FIX|CLOSE
vol_profile(instrument, hour_of_week, var_1m)      vol_level(instrument, date, level)

venues(id, tz, kind)   venue_sessions(venue, dow, open_local, close_local, name)
venue_holidays(venue, date, kind)                  -- closed|half|no_night
econ_events(id, ts, country, currency, name, importance, forecast, previous, actual,
            actual_source, surprise_z)

impact_cards(id, article_id, role, model_alias, model_version, adapter_version,
             prompt_version, context_pack_version, t_ref, card jsonb, n_samples,
             sample_dispersion, valid, latency_ms, created_at)
        -- role: champion|challenger|control

predictions(id, card_id NULL, instrument, venue, horizon, t_ref, model, theta_version,
            p_up, p_flat, p_down, mu_z, q10, q50, q90, created_at)
        -- model: BASE_RW|BASE_MOM|BASE_PRICE|BASE_SENT|LLM_RAW|M0|M1|M2|ENS

outcomes(id, instrument, venue, t_ref, horizon, ret_log, z, pre_z_60m, cls,
         clean_weight, confounders jsonb, resolved_at)
scorecards(prediction_id, outcome_id, dir_hit, brier, logloss, crps, abs_err_z,
           timing_err, relevance_err, posthoc_ok, attribution jsonb)

theta_snapshots(version, parent_version, params jsonb, reason, metrics jsonb, created_at)
source_stats(source_id, instrument, event_type, venue, n, alpha, beta, trust_mean, trust_lcb,
             lead_score, pre_mean, post_mean, originality, echo_delay_med_s, inflation,
             class, valid_from)                     -- NULL ve sloupci = „všechny"
latency_stats(group_key, venue, instrument, n, profile jsonb, peak_lag_min, half_width_min,
              prop_delay_med_min, valid_from)
analogues(id, cluster_id, instrument, summary_en, embedding vector, z_by_horizon jsonb,
          llm_dir, resolved_at)
model_artifacts(id, kind, version, path, metrics jsonb, status, created_at)
        -- kind: M1|M2|prefilter|lora ; status: shadow|champion|retired
experiments(id, kind, champion, challenger, started_at, ended_at, n_clean,
            metric_delta, p_value, decision)
jobs(id, kind, payload jsonb, status, run_after, attempts, locked_by, locked_at)
feed_health(source_id, ts, ok, n_new, latency_ms, error)
worker_heartbeats(host, ts, payload jsonb, boot_report jsonb)   -- kap. 18
```

Každá statistika, která vstupuje do predikce (`source_stats`, `latency_stats`, `theta_snapshots`, `model_artifacts`), je **verzovaná časem** (`valid_from`). Predikce smí použít jen verzi platnou v `t_ref`.

## 7. Pipeline článku

1. **Ingest.** Polling s podmíněným GET (ETag / If-Modified-Since). `published_at` z feedu, `first_seen_at` = čas prvního zachycení. Když `published_at` chybí, je v budoucnosti nebo je při prvním zachycení starší než 24 h → `published_precision = unknown` a pro výpočty se bere `first_seen_at`.
2. **Plný text.** Stáhni stránku, vytěž hlavní text (Go readability). U `paywalled` jen titulek + perex.
3. **Jazyk.** Detekuj; nepřekládej (Analytik čte originál).
4. **Embedding.** Titulek + prvních 512 tokenů → `pgvector`. Vícejazyčný model přes LiteLLM alias `embed`.
5. **Cluster.** Kosinová podobnost ≥ 0,86 s centroidem clusteru mladšího 48 h → přiřaď; jinak nový cluster. `cluster_rank` = pořadí podle `published_at`. Práh je konfigurace; v F1 ho dolaď na 200 ručně posouzených párech.
6. **Prefilter.** v0: vícejazyčné seznamy klíčových slov per instrument (`config/keywords.yaml`) NEBO zero-shot skóre malého encoderu z notebooku (kap. 11), pokud je k dispozici; článek projde, když vyhoví aspoň jednomu. v1 (F3a): klasifikátor destilovaný z relevance Analytika; práh nastav na recall ≥ 0,95.
7. **Echo.** Článek s `cluster_rank` > 5 a podobností > 0,95 k už ohodnocenému článku téhož clusteru LLM nevolá: zdědí kartu s příznakem `echo`. Do statistik originality zdroje se počítá dál.
8. **Kontextový balíček** (jen informace dostupné v `t_ref`):
   - stav instrumentů: poslední cena, výnosy za 15 min / 1 h / 1 den v σ, režim volatility, tabulka σ pro všechny horizonty;
   - stav trhů: otevřeno/zavřeno, minuty do otevření;
   - ekonomické události ±6 h s konsenzem;
   - posledních 5 titulků téhož clusteru a 10 posledních relevantních titulků instrumentu;
   - kalibrační poznámky a analogie (od F4; kap. 14).
9. **Analytik.** Volání přes LiteLLM alias `analyst`, strukturovaný výstup podle JSON schématu (vLLM: `response_format: {type: "json_schema", …}` nebo `extra_body.structured_outputs.json`; staré `guided_json` bylo odstraněno ve v0.12). Výchozí `n_samples = 3`, `temperature = 0.7`; agregace: průměr číselných polí, většina u kategorií; `sample_dispersion` = směrodatná odchylka skóre směru.
10. **`t_ref`** = čas uložení karty (od kdy byl signál použitelný). Cíl: medián `first_seen_at → t_ref` pod 3 min.
11. **Predikce.** `critic-infer` vytvoří řádky `predictions` pro každý dotčený instrument × horizont × model.

**Kolo** = (a) vznik nové karty → přepočet predikcí dotčených instrumentů; (b) pravidelný snímek stavu každých 15 min.

### Prompt v0 (`config/prompts/analyst_v0.txt`)

```
You are a macro, FX and precious-metals analyst. Read ONE news article and estimate its
MARGINAL impact on the listed instruments.

As-of time: {t_ref_utc}. Use only information available at that time. Do not use any
knowledge of what happened afterwards.

Quoting convention:
- USDJPY up = USD stronger, JPY weaker. USDCNH up = USD stronger, CNH weaker.
- XAUUSD, XAGUSD, XPTUSD, XPDUSD up = the metal gets more expensive in USD.

Rules:
1. Estimate the marginal effect given what the market already knows (see context:
   recent headlines, recent price moves, consensus).
2. If the article mainly describes a price move that already happened, set
   is_post_hoc=true and magnitude_sigma=0.
3. Most articles move nothing. When unsure: low relevance, high p_flat, magnitude_sigma=0.
4. magnitude_sigma is in units of the typical move for the peak horizon (sigma table in context).
5. Output JSON only, following the schema.

{calibration_hints}
{analogues}
---
{context_pack}
---
Source: {source_name} ({country}, {lang}) | Published: {published_at_utc}
Title: {title}
{body_truncated}
```

## 8. Karta dopadu (JSON schéma v1)

```json
{
  "schema_version": "1",
  "article": {
    "event_type": "cb_speech",
    "event_subtype": "boj_governor_hawkish",
    "scheduled": false,
    "event_time_utc": "2026-12-08T02:10:00Z",
    "event_time_confidence": 0.7,
    "is_post_hoc": false,
    "factuality": "official_statement",
    "novelty_self": 0.8,
    "summary_en": "max 40 words",
    "entities": ["BoJ"]
  },
  "impacts": [
    {
      "instrument": "USDJPY",
      "relevance": 0.9,
      "p_up": 0.15,
      "p_flat": 0.25,
      "p_down": 0.60,
      "magnitude_sigma": 1.0,
      "peak_horizon": "1h",
      "persistence": "days",
      "surprise": 0.6,
      "priced_in": 0.3,
      "channel": "rate_differential",
      "first_reacting_venue": "FX_TOKYO",
      "confidence": 0.6
    }
  ],
  "rationale": "max 80 words"
}
```

Výčty:

- `event_type`: `cb_decision`, `cb_speech`, `cb_minutes`, `fx_intervention_actual`, `fx_intervention_verbal`, `fixing_signal`, `macro_release`, `fiscal_political`, `geopolitical_shock`, `trade_tariffs_sanctions`, `physical_demand_supply`, `market_structure`, `positioning_flows`, `analyst_forecast`, `market_wrap`, `other`
- `factuality`: `official_statement`, `data_release`, `named_source_report`, `unnamed_sources`, `rumor`, `opinion_analysis`, `forecast`
- `magnitude_sigma`: `0`, `0.25`, `0.5`, `1`, `2`, `3`
- `peak_horizon`: `15m`, `1h`, `4h`, `1d`, `3d` (stejná množina **H** jako u predikcí)
- `persistence`: `minutes`, `hours`, `days`, `weeks`
- `channel`: `rate_differential`, `risk_sentiment`, `real_yields`, `usd_liquidity`, `physical_demand`, `intervention_risk`, `policy_signal`, `other`
- `relevance`, `surprise`, `priced_in`, `confidence`, `novelty_self` ∈ [0, 1]; `p_up + p_flat + p_down = 1`

## 9. Labely a scorecard („jak moc se velký model spletl")

Pro každou predikci (instrument *i*, horizont *h* ∈ **H**):

- `ret_log = ln(mid(t_ref + h) / mid(t_ref))`, *h* v tržním čase instrumentu.
- Očekávaná volatilita: `σ_h² = vol_level(i, den)² × Σ vol_profile(i, hodina_týdne)` přes minuty okna. `vol_profile` = medián čtverců 1min výnosů za 60 dní; `vol_level` = EWMA (poločas 20 obchodních dní) poměru realizované a profilové volatility.
- `z = ret_log / σ_h`. Třída: `up` když z > +δ, `down` když z < −δ, jinak `flat`; δ = 0,5.
- `pre_z_60m` = normalizovaný výnos v okně [`published_at` − 60 min, `t_ref`] — co už trh udělal před námi.
- Mimo seanci trhu se seancemi: reference = poslední close, cíl = cena *h* tržních minut po otevření; samostatně se ukládá label `gap`.
- `clean_weight = 1 / (1 + k)`, kde *k* = počet jiných clusterů s relevancí ≥ 0,5 pro týž instrument, jejichž první publikace padla do [`t_ref` − min(h, 2 h), `t_ref` + h]. Když do okna spadá ekonomická událost vysoké důležitosti pro dotčené měny a cluster o ní není → `clean_weight × 0,25`.
- Outcome se počítá, jakmile jsou k dispozici Dukascopy data (job každých 5 min).

**Scorecard** per predikce:

| Pole | Význam |
|---|---|
| `dir_hit` | trefil třídu |
| `brier`, `logloss` | kvalita pravděpodobností |
| `crps` | kvalita rozdělení (z kvantilů) |
| `abs_err_z` | chyba síly: \|μ_z − z\| |
| `timing_err` | předpovězený `peak_horizon` vs. horizont s největším \|z\| |
| `relevance_err` | planý poplach (relevance ≥ 0,5, ale \|z\| < δ na všech horizontech) / zmeškaná zpráva (relevance < 0,2 a cluster měl \|z\| ≥ 2) |
| `posthoc_ok` | `is_post_hoc` sedí s velkým `pre_z_60m` |

Scorecard se ukládá pro **`LLM_RAW`** (surová karta bez θ) i pro kalibrované modely. Rozdíl = přínos Kritika; `LLM_RAW` v čase = zlepšování samotného LLM.

## 10. Tunicí parametry θ (`config/theta_init.yaml`)

Dědičnost: buňka bez dostatku dat (n < 30) přebírá hodnotu rodiče (např. `event_type × instrument` → `event_type` → globál), s plynulým přechodem podle n.

| Sk. | Parametr | Úroveň | Start | Meze | Ladí se |
|---|---|---|---|---|---|
| **A — karta → pohyb** | `gain` (σ pohybu na jednotku signálu) | event_type × instrument | 0 | 0–3 | denně |
| | `bias` (drift nezávislý na zprávách) | instrument × horizont | 0 | ±0,3 | denně |
| | `s_res` (šum predikce) | instrument × horizont | 1,0 | 0,5–2 | průběžně |
| | `tau_rise_min` (náběh dopadu) | event_type | 30 | 1–720 | týdně |
| | `half_life_min` (vyprchání přechodné části) | event_type | 1440 | 15–10080 | týdně |
| | `persist` (trvalý podíl dopadu) | event_type | 0,5 | 0–1 | týdně |
| **B — zdroj** | `trust` (α, β) | zdroj (× instrument, × event_type, × venue) | Beta(2, 2) | — | po každém outcome |
| | `lead` (předbíhá / dobíhá cenu) | zdroj | 0 | — | po každém outcome |
| | `originality`, `echo_delay` | zdroj | — | — | po každém clusteru |
| | `inflation` (přehánění síly) | zdroj | 1,0 | 0,5–5 | denně |
| **C — zpoždění a místo** | `prop_delay_min` | skupina zdrojů × venue | 0 | 0–720 | týdně |
| | `session_gain` | venue × seance | 1,0 | 0,25–2 | týdně |
| | `closed_carry` (přenos do otevření) | venue | 0,5 | 0–1 | týdně |
| **D — skládání** | `novelty_decay` (váha k-tého článku clusteru) | globál | 0,5 | 0,1–0,95 | týdně |
| | `conflict_penalty` (zdroje si odporují) | globál | 0,5 | 0–1 | týdně |
| | `priced_in_discount` | globál | 0,5 | 0–1 | týdně |
| | `surprise_weight` | globál | 0,5 | 0–1 | týdně |
| | `posthoc_discount` | globál | 1,0 | 0–1 | týdně |
| | `dispersion_penalty` (neshoda vzorků LLM) | globál | 0,5 | 0–1 | týdně |
| | `min_relevance` (práh „zdrž se") | globál | 0,3 | 0,1–0,7 | týdně |
| **E — režim** | `vol_gain[low\|normal\|high]` | instrument | 1,0 | 0,5–2 | týdně |
| | `trend_gain[with\|against]` | instrument | 1,0 | 0,5–2 | týdně |
| | `risk_gain[on\|off]` (F5, jen s intradenní proxy) | instrument | 1,0 | 0,5–2 | týdně |
| | `zone_cap` (intervenční úrovně USDJPY, vzdálenost od hrany pásma CNY) | instrument | vypnuto | ručně | ručně |
| **F — prompt** | `rubric_version`, `fewshot_k` (0–8), `fewshot_policy`, `n_samples` (1/3/5), `temperature`, `context_pack_version`, `max_article_tokens`, `lang_mode` | globál | v0, 0, —, 3, 0,7, v0, 3000, original | — | experimenty (střední smyčka) |
| **G — váhy** | `adapter_version` | globál | žádný | — | pomalá smyčka |

## 11. Kritik: modely

### M0 — parametrický, čitelný

Pro kartu článku od zdroje *s*, pořadí *j* v clusteru, typ události *e*, instrument *i*:

```
d      = p_up − p_down                                   # −1..1
m      = magnitude_sigma / inflation[s]
w_src  = clamp(2·(trust_lcb[s,i] − 0.5), 0, 1) · (0.5 + 0.5·lead_norm[s])
w_nov  = novelty_decay^(j−1)
w_pi   = 1 − priced_in_discount · priced_in
w_sur  = (1 − surprise_weight) + surprise_weight · surprise
w_rel  = relevance, pokud relevance ≥ min_relevance, jinak 0
w_ph   = 1 − posthoc_discount · is_post_hoc
w_dis  = 1 − dispersion_penalty · min(1, sample_dispersion)
x      = d · m · w_src · w_nov · w_pi · w_sur · w_rel · w_ph · w_dis
         · session_gain[v, seance] · vol_gain · trend_gain

R(h)   = (1 − exp(−h' / tau_rise)) · (persist + (1 − persist) · 0.5^(h' / half_life)),
         h' = max(0, h − prop_delay)                     # v tržních minutách

μ_card(i, h)    = gain[e,i] · x · R(h)
μ_cluster(i, h) = Σ_j μ_card · (1 − conflict_penalty · neshoda),
                  neshoda = 1 − |Σ sign·w| / Σ w
μ(i, t, h)      = bias[i,h] + Σ přes clustery mladší 3 dnů:
                  μ_cluster(stáří + h) − μ_cluster(stáří)     # jen dosud nerealizovaná část

p_up   = 1 − Φ((δ − μ) / s_res),  p_down = Φ((−δ − μ) / s_res),  p_flat = zbytek
q      = μ + s_res · Φ⁻¹(q)
```

`trust_lcb` = 20% kvantil Beta(α, β); `lead_norm = sigmoid(lead / 0.25)`.
Se startovním θ je `gain = 0` → μ = 0 → M0 ≡ `BASE_RW` (test v F3a).

**Aktualizace:**

- `trust`: jen z **`LLM_RAW`** směru na čistých událostech (|d| ≥ 0,3, relevance ≥ 0,5, horizont = `peak_horizon` karty). Zásah = znaménko sedí a |z| ≥ δ; chyba = opačné znaménko a |z| ≥ δ; |z| < δ = půl na půl. `α ← λα + cw·zásah`, `β ← λβ + cw·chyba`, λ = 0,5^(Δdny/60). Apriorní rozdělení buňky = posterior rodiče přeškálovaný na sílu 4.
- `gain`: denně vážená hřebenová regrese `z ~ gain·(x·R(h))` per event_type × instrument na klouzavém okně 90 dní, váhy `clean_weight`, shrinkage k rodiči. `bias[i,h]` = vážený průměr reziduí za stejné okno.
- `s_res`: exponenciálně vážená směrodatná odchylka reziduí.
- `tau_rise`, `half_life`, `persist` a skupiny C–E: týdně Optuna (TPE, 200 pokusů), cíl = průměrné CRPS vážené `clean_weight`, walk-forward (5 rozšiřujících se foldů, embargo = nejdelší horizont). Nové θ se přijme jen při zlepšení ≥ 1 % na validaci vpřed a párovém bootstrapu p < 0,1.
- Každá změna = nový řádek `theta_snapshots` s důvodem a metrikami.

### M1 — gradient boosting (vyzyvatel)

LightGBM per horizont: kvantilová regrese z (0,1 / 0,5 / 0,9) + tříd. klasifikátor. Vstupy: všechna pole karty, statistiky zdroje platné v `t_ref`, rysy clusteru (pořadí, počet zdrojů, jazyky, stáří), rysy trhu a geografie (kap. 13), režim (volatilita, trend, `pre_z_60m`), makro stav, výstup M0. Trénink každou noc na notebooku; aktivace od 1 000 vyřešených řádků; purged walk-forward.

### M2 — malý textový model (kontrola, od F6)

Vícejazyčný encoder do ~300 M parametrů (vejde se do 4 GB při fp16, batch 8, délka 256), fine-tuning text → třída z pro 1 h a 1 den. Odpovídá na otázku: *přidává velký LLM něco nad malý model učený přímo na výsledcích?*

### Baseline modely na notebooku (od F0)

Dávkové úlohy přes `api`; výpadek notebooku je jen zpozdí, pipeline na nich nestojí.

- **`BASE_PRICE` — jen z cen.** Malý sekvenční model (GRU nebo 1D-CNN, do 5 M parametrů) nad posledními 240 minutovými výnosy + hodina týdne + `vol_level` → třída z pro každý horizont. Trénink na 2 letech 1m barů z Dukascopy (jsou k dispozici hned), walk-forward po měsících, přetrénování týdně. Odpovídá na otázku: *přidávají zprávy něco nad samotnou historii ceny?* Přísnější laťka než `BASE_RW`.
- **`BASE_SENT` — tón článku.** Malý vícejazyčný encoder ohodnotí titulek + perex každého článku hned po ingestu → `articles.sent_score` ∈ [−1, 1]. Predikce: směr = znaménko tónu × znaménko naučené per instrument, síla z jednoho zesílení per instrument. Laťka, kterou musí Analytik překonat; díky F0 má historii od prvního článku.
- **Prefilter zero-shot (od F1).** Stejný encoder: podobnost článku s krátkým popisem tématu každého instrumentu → `prefilter_score`. Šetří čas Sparku dřív, než je z čeho destilovat.

### Ostatní

- `ENS`: vážený průměr M0/M1/M2, váhy = softmax(−logloss za 30 dní).
- Prefilter v1: logistická regrese nad embeddingy (nebo malý encoder), cílová proměnná = relevance Analytika ≥ 0,3.
- Atribuce chyb: SHAP nad M1 → která pole karty jsou nespolehlivá (vstup pro hinty).

## 12. Klasifikátor zdrojů

Počítá se z čistých článků s jasným směrem (|d| ≥ 0,3), s exponenciálním zapomínáním (poločas 60 dní), pro zdroj celkem i pro buňky zdroj × instrument / × event_type / × venue.

| Metrika | Výpočet | Co říká |
|---|---|---|
| `trust` | Beta posterior zásahů směru (kap. 11) | jak často čtení tohoto zdroje sedí s tím, co se stane |
| `lead_score` | `post_mean − pre_mean`; `post` = sign(d)·z za 1 h po publikaci, `pre` = sign(d)·`pre_z_60m` | > 0: předbíhá cenu; < 0 při `pre` > 0: jen vysvětluje, co už proběhlo |
| `originality` | podíl clusterů (≥ 3 zdroje), kde je zdroj první nebo do 2 min od prvního | kdo zprávy přináší |
| `echo_delay` | medián (publikace zdroje − první publikace v clusteru) | jak pozdě přebírá |
| `inflation` | medián (magnitude z karty / max(\|z\|, 0,25)) na zásazích | jak moc podání zprávy přehání |
| `yield` | relevantní články / den | zda se vyplatí zdroj číst a jak často |

**Třídy (pro dashboard a váhy):** `primary` (oficiální, vysoká originalita) · `fast_wire` (echo < 2 min, lead ≥ 0) · `leader` (trust_lcb > 0,55 a lead > 0) · `commentator` (pre ≫ post) · `echo` (originalita < 5 %, zpoždění > 15 min) · `noise` (trust_lcb ≤ 0,5 při n ≥ 100) · `unproven` (n < 30).

Pojistky: vlastní odhad buňky až od n = 30; povýšení na `leader` vyžaduje potvrzení na dalších 30 čistých událostech; při stovkách buněk vždy některé vypadají dobře náhodou → proto shrinkage a dolní mez místo průměru.

## 13. Zpoždění a geografie

**Rozklad zpoždění:** `T = T_publish + T_spread + T_closed + T_react`

| Složka | Odhad |
|---|---|
| `T_publish` (událost → zdroj publikuje) | medián `published_at − event_time_utc` per zdroj (kde `event_time_confidence` ≥ 0,6) |
| `T_spread` (zdroj → jazyk a region trhu) | z clusterů: `lang_bridge[ja→en]`, `lang_bridge[zh→en]` = medián mezi prvním článkem v jazyce A a v jazyce B; obdobně `region_bridge[region zdroje → region trhu]` |
| `T_closed` (trh zavřený) | deterministicky z kalendáře seancí |
| `T_react` (reakce otevřeného trhu) | profil odezvy níže |

**Profil odezvy** per (skupina zdrojů × venue × instrument): průměr sign(d)·z v oknech tržního času `[−60..0]`, `0–5`, `5–15`, `15–60 min`, `1–4 h`, `4–24 h`, `1–3 d` → `peak_lag_min`, `half_width_min`, uloženo v `latency_stats.profile`. Vlastní odhad od n = 100, jinak rodič (region × kind → kind → globál).

**Globální vs. lokální složka.** Lokální trhy z velké části jen dohánějí globální cenu. Proto zvlášť:

- `SGE_PREMIUM = Au99.99 [CNY/g] − XAUUSD × USDCNY / 31,1034768`
- `CNH_CNY_SPREAD = USDCNH − USDCNY`; překvapení fixingu = fixing − předchozí close 16:30
- `XAUJPY = XAUUSD × USDJPY`

Zpráva se hodnotí vůči globálnímu instrumentu a zvlášť vůči lokální složce. `closed_carry[venue]` = regrese rezidua otevíracího gapu (po odečtení pohybu 24h proxy během zavření) na signál nasbíraný mimo seanci.

**Rysy pro M1:** země/region/jazyk zdroje, vztah k trhu (stejná země / region / jinde), shoda jazyka, lokální hodina zdroje a trhu, otevřeno/zavřeno, minuty do/od otevření, překryv seancí, příznaky svátků, minuty do nejbližšího fixingu.

## 14. Tři tunicí smyčky

| Smyčka | Perioda | Co mění | Kde |
|---|---|---|---|
| **Rychlá** | po každém outcome / denně | scorecardy, statistiky zdrojů, `s_res`, `gain`, `bias` | notebook → snapshot na JODA |
| **Střední** | denně / týdně | kalibrační poznámky a analogie v promptu, varianty promptu, θ skupin A(čas)/C/D/E | notebook + Spark (inference) |
| **Pomalá** | měsíčně (F6) | váhy LLM přes LoRA | Spark |

**Střední smyčka:**

- **Kalibrační poznámky** (≤ 200 tokenů, generuje Kritik denně): systematické chyby `LLM_RAW` per event_type × instrument — poměr odhadované a skutečné síly, úspěšnost směru, posun načasování. Jen buňky s n ≥ 30 a významným efektem. Vkládají se do `{calibration_hints}`.
- **Paměť analogií:** pro nový článek top-k podobných vyřešených čistých událostí (stejný instrument, `resolved_at < t_ref`) se skutečným z po horizontech; aspoň jedna, kde realita odporovala odhadu LLM. Vkládají se do `{analogues}`.
- **Experimenty:** vyzyvatel (`role = challenger`) hodnotí 25 % článků souběžně se šampionem.

**Brána pro povýšení** (prompt, θ, model, adaptér): aspoň 14 dní a 300 čistých událostí ve stínu; zlepšení forward log-loss ≥ 1 % s párovým blokovým bootstrapem p < 0,1; žádný instrument horší o > 2 %. Jinak zamítnuto a zapsáno do `experiments`.

**Kontrola:** `role = control` = zmrazený prompt v0 + θ_init + základní model na 10 % článků natrvalo. Měří souhrnný přínos ladění a odhalí zhoršení.

**Pomalá smyčka (LoRA):**

- Podmínky: ≥ 5 000 karet s `clean_weight` ≥ 0,5 a ≥ 90 dní dat vpřed (odhad: 6+ měsíců sběru; upřesní tabulka síly testu z kap. 16). Počítají se jen karty z `run_id = 'live'` a z čistého okna replaye.
- Dataset: vstup = prompt bez poznámek a analogií; cíl = karta šampiona s opravenými poli: pravděpodobnosti `(1 − ρ)·kalibrované + ρ·skutečná třída`, ρ = 0,3·`clean_weight`; `magnitude_sigma` a `peak_horizon` analogicky ke skutečnosti. Váha vzorku = `clean_weight × min(1, |z|)`; 30 % příkladů „nic se nestalo".
- Dělení jen časové: starších 80 % trénink, posledních 20 % validace.
- Trénink: QLoRA (rank 16, lr 1e-4, 2 epochy) stejným nástrojem jako AgentTune; servírování adaptéru ve vLLM jako nový alias (**OVĚŘIT** aktuální volby vLLM pro LoRA).
- Povýšení jen přes bránu výše.

## 15. Evaluace

**Baseline:** `BASE_RW` (žádná změna), `BASE_MOM` (pokračování posledního pohybu), `BASE_PRICE` (malý model jen z cen), `BASE_SENT` (tón článku z malého encoderu → směr), `LLM_RAW`. Popis v kap. 11.

**Metriky** per instrument × horizont × event_type: log-loss, Brier, CRPS, úspěšnost směru mimo `flat`, IC (Spearman μ vs. z), kalibrace (spolehlivostní diagram, ECE), pokrytí q10–q90; skill = 1 − metrika / metrika `BASE_RW`. Vždy s n a `clean_weight`.

**Papírové P&L (jen metrika):** pozice = sign(μ) při |μ| > 0,3; držení h; náklad = spread při vstupu i výstupu.

**Významnost:** párový blokový bootstrap po dnech (1 000 převzorkování), Diebold–Mariano.

**Tvrdá pravidla proti úniku informací:**

1. Každý vstup predikce má čas platnosti ≤ `t_ref`. Test: přehrání minulého dne se stavem DB „k tehdejšímu času" dá identické predikce.
2. `model_cutoff_date` v konfiguraci. Článek s `published_at ≤ cutoff + 30 dní` → `contaminated = true`: vyřazen z evaluace i ze statistik zdrojů.
3. Zpětně stažené zprávy se hodnotí jen pro období po cutoffu a jen v replay běhu (kap. 16), nikdy v `run_id = 'live'`. Ceny lze stahovat zpětně libovolně.
4. Jen časová dělení; embargo = nejdelší horizont.
5. Výměna základního LLM = nový cutoff a nový běh `control`.

**Předem daná kritéria úspěchu** (vyhodnotit po 90 dnech živého běhu od F3c; délku uprav podle tabulky síly testu z kap. 16, a to před začátkem měření). Počítá se jen `run_id = 'live'`; výsledky replaye jsou vývojová data, ne důkaz.

- `ENS` má skill > 0 vůči `BASE_RW` i `BASE_PRICE` s p < 0,05 aspoň v jedné z předem zvolených kombinací {`USDJPY`, `XAUUSD`} × {1 h, 1 den};
- `LLM_RAW` poráží `BASE_SENT`;
- žebříček zdrojů je stabilní (pořadová korelace 2. vs. 3. měsíc > 0,3).

Nesplněno → systém zůstává jako monitor zdrojů a latence; ladění LLM (F6) se nespouští.

## 16. Ověření na minulosti: simulace a replay

Před laděním naživo projde pipeline dvěma zkouškami. Třetí stupeň (běh vpřed) zůstává jediným důkazem.

| Stupeň | Co běží | Co ověří | Co neověří |
|---|---|---|---|
| **S1 — syntetický svět** | Kritik bez LLM; skutečné ceny + vložené dopady se známou pravdou | že smyčky najdou signál, který tam je, a žádný nenajdou tam, kde není; kolik událostí je k tomu potřeba | kvalitu Analytika, zdrojů a časů |
| **S2 — replay nedávné minulosti** | celá pipeline včetně LLM na článcích po cutoffu modelu, simulované hodiny | průchodnost ve velkém, první θ a statistiky zdrojů, první odhad skillu | latenci vlastního sběru, pořadí zdrojů v minutách, skill vpřed |
| **S3 — běh vpřed** | živý provoz (kap. 15) | skutečný skill | — |

### Společný základ

- `Clock` a `run_id` podle kap. 3. Replay řídí `cmd/tb replay --from --to --run-id`: posouvá hodiny po událostech (článek, minuta cen, plánovaný job) v pořadí času; resolver outcome, denní fit a týdenní Optuna se spouštějí podle simulovaného času, ne skutečného.
- Každý běh má řádek v `runs` s konfigurací a seedem. Stejný seed a stejná konfigurace musí dát stejný výsledek (u LLM `temperature = 0`).
- Výchozí pro replay: `n_samples = 1` (rychlost a opakovatelnost); rozdíl proti živému nastavení je zapsán v `runs.config`.

### S1 — syntetický svět (`py/critic/sim`, běží na notebooku)

1. **Základ:** skutečné 1m ceny instrumentu z Dukascopy. Zůstane reálný šum, volatilita i seance.
2. **Svět se známou pravdou θ\*:**
   - 40 zdrojů s předepsanou spolehlivostí směru (0,45–0,75), předstihem nebo zpožděním vůči ceně, zpožděním přebírání a přeháněním;
   - události jako Poissonův proces (~10 denně na instrument) s typem, skutečným směrem a silou; každý typ má své skutečné `gain`, `tau_rise`, `half_life`, `persist`;
   - ke každé události cluster syntetických karet (jako od Analytika): směr správně s pravděpodobností zdroje, síla zašuměná a přehnaná podle zdroje, chyba načasování, plané poplachy (karty bez dopadu) a články „po bitvě".
3. **Vložení dopadu:** k logaritmu ceny se přičte `směr · síla · gain* · R*(t) · σ_h`. Pravda je uložena stranou a Kritik ji nevidí.
4. **Běh:** karty jdou rovnou do `impact_cards` (bez LLM), Kritik běží přes hodiny `sim`.

| Scénář | Nastavení | Co musí vyjít |
|---|---|---|
| A — nulový svět | žádný vložený dopad | skill ≈ 0; žádný zdroj `leader` nad rámec náhody; brána zamítne ≥ 90 % vyzyvatelů (20 běhů) |
| B — slabý signál | dopad vysvětluje ~1 % rozptylu z | signál se najde; změřit, po kolika událostech |
| C — silný signál | ~5 % rozptylu z | `gain` v ±30 % pravdy; `tau_rise` a `half_life` v 0,5–2× pravdy; pořadová korelace `trust` vs. skutečná spolehlivost ≥ 0,7; znaménko `lead` správně u ≥ 90 % zdrojů s n ≥ 100 |
| D — zlom | zdroj v půlce ztratí spolehlivost | `trust_lcb` klesne pod 0,5; zapsat, po kolika událostech |
| E — brána | jeden dobrý a jeden špatný vyzyvatel | dobrý přijat, špatný zamítnut |

**Hlavní výstup: tabulka síly testu** do `docs/DECISIONS.md`. Pro velikost efektu {0,5 %, 1 %, 2 %, 5 % rozptylu z} počet čistých událostí, po kterém má `ENS` skill > 0 s p < 0,05 v 80 % běhů. Podle ní se před startem F3c nastaví délka měření vpřed (kap. 15) a práh pro LoRA (kap. 14). Když vyjde, že 90 dní nestačí ani na efekt 2 %, řekni to Ol1novi dřív, než se začne měřit.

### S2 — replay nedávné minulosti (s LLM)

**Okno:** od `model_cutoff_date + 30 dní` do dneška. Jen čisté období (kap. 15, pravidlo 2).

**Data:**

- Zprávy do ~3 měsíců zpět: GDELT DOC, režim seznamu článků s `startdatetime` / `enddatetime`.
- Starší zprávy: soubory GDELT GKG 2.0 (od února 2015; URL, zdroj, témata, tón) — text dotáhni z URL; část odkazů bude mrtvá nebo za paywallem.
- Archivy primárních zdrojů (Fed, BoJ, PBoC, japonské ministerstvo financí): tiskové zprávy a projevy s datem a časem.
- Archivy tieru B jen tam, kde to podmínky webu dovolují.
- Ceny: Dukascopy. Skutečné hodnoty makrodat tak, jak byly známé v daný den: ALFRED (FRED API s `realtime_start` / `realtime_end`). Historický konsenzus jen kde je dostupný; jinak `surprise` odhadne Analytik z textu.

**Omezení (zapiš k výsledkům):**

- `published_at` má jen přesnost zdroje (GDELT 15 min) → v replayi hodnoť pouze horizonty ≥ 1 h;
- `first_seen_at` neexistuje → nastav `published_at + typická latence druhu zdroje` (konfigurace); `originality`, `echo_delay` a `latency_stats` z replaye označ `provisional`;
- chybí čínské linky 7×24 a squawk (nemají archiv) a smazané či přepsané články → pokrytí je děravé a vychýlené k tomu, co přežilo.

**Protokol proti přeučení na minulost:**

- Okno rozděl chronologicky: **dev** (první 2/3) pro ladění promptu a θ, libovolně často; **holdout** (poslední 1/3) se pustí jednou se zmrazenou konfigurací a výsledek se zapíše.
- Každé další puštění holdoutu zvýší `runs.holdout_looks` a jeho výsledek se už nesmí uvádět jako ověření.
- Velký propad skillu mezi dev a holdoutem = přeučení → zjednodušit (méně laděných parametrů), ne ladit dál.
- Do živého provozu přechází θ a `source_stats` z replaye jen jako apriorní odhad s poloviční vahou (α, β i efektivní n × 0,5).

**Náklady:** úzké hrdlo je inference LLM (desítky tisíc karet) → přes Spark broker s nízkou prioritou; po prvním dni replaye zapiš odhad celkové doby.

### Starší minulost (před cutoffem)

- Produkční model na článcích před cutoffem: jen funkční a zátěžový test. Skill označ `contaminated` a nikde ho nevykazuj.
- Volitelně „stroj času": chronologicky konzistentní modely (ChronoGPT, ročníky 1999–2024 na Hugging Face) nebo starší model s dřívějším cutoffem → delší čisté okno pro test smyček přes změny režimu trhu. Mají slabší porozumění textu a míří hlavně na angličtinu; výsledky nejsou srovnatelné s Analytikem.

### Co minulost neověří

Latenci a spolehlivost vlastního sběru, skutečné pořadí zdrojů v minutách, chování v novém režimu trhu a skill vpřed. Proto S3 a kritéria z kap. 15.

## 17. Fáze

Každá fáze je samostatně testovatelná; další začíná až po splnění akceptace.

**F0 — data.** Repo, compose, migrace; rozhraní `Clock` a `run_id` ve schématu (kap. 3); notebook nastavený pro nepřetržitý provoz (kap. 18: `tb notebook install`, `tb-guard`, heartbeat); na notebooku `BASE_PRICE` (trénink na 2 letech cen) a `BASE_SENT` (skórování článků od prvního dne); `sources.yaml` (≥ 40 zdrojů A/B + GDELT dotazy + čínské linky přes sidecar); `fetch-prices` (Dukascopy backfill 2 roky 1m barů pro 6 instrumentů + hodinový přírůstek, gold-api po 60 s, OANDA za přepínačem); seance, svátky 2026–2027, fixingy (PBoC, SGE, LBMA); ekonomický kalendář; `feed_health`; Grafana „Data".
*Akceptace:* 7 dní v kuse ≥ 99 % očekávaných minutových barů v otevřených hodinách; ≥ 95 % feedů zdravých; audit časů na 100 náhodných článcích (nesoulad `published_at` < 5 %); CI test hodin prochází; `BASE_PRICE` má walk-forward výsledek za poslední rok a `sent_score` se plní; `tb doctor notebook` bez chyb a všechny zkoušky obnovy z kap. 18 zapsané v `DECISIONS.md`.

**F1 — Analytik v0.** Embeddingy, clustery, prefilter v0 (klíčová slova + zero-shot z notebooku), kontextový balíček v0, karta se strukturovaným výstupem, 3 vzorky, echo.
*Akceptace:* validní JSON ≥ 99 %; medián `first_seen → t_ref` < 3 min; přesnost clusterů ≥ 0,9 na 200 párech; Ol1n projde 50 karet a poznámky jdou do `DECISIONS.md`.

**F2 — labely a skóre.** `vol_profile`, `vol_level`, tržní čas, outcome, `clean_weight`, scorecardy, baseline + `LLM_RAW`, Grafana „Skill".
*Akceptace:* unit testy tržního času (přechod letního času, víkend, svátek, polední pauza SGE); test přehrání (pravidlo 1); směrodatná odchylka z per instrument × horizont v 0,85–1,15 za 30 dní.

**F3a — Kritik na syntetickém světě (S1).** `source_stats` a třídy zdrojů, `theta_snapshots`, M0 v `critic-infer`, denní fit na notebooku, M1 od 1 000 řádků, `ENS`, brána; generátor světa a scénáře A–E (kap. 16). Nepotřebuje LLM.
*Akceptace:* M0 s θ_init ≡ `BASE_RW`; scénáře A–E splněny; tabulka síly testu v `DECISIONS.md`; každá predikce nese `theta_version` a `run_id`.

**F3b — replay nedávné minulosti (S2).** `cmd/tb replay`, backfill zpráv po cutoffu, dělení dev / holdout, prefilter v1, Grafana „Zdroje" s přepínačem běhu.
*Akceptace:* replay proběhne bez ručního zásahu; test přehrání (kap. 15, pravidlo 1) platí; výsledky dev i holdout v `DECISIONS.md` včetně omezení; holdout puštěn právě jednou.

**F3c — spuštění naživo.** Živý Kritik startuje z apriorních odhadů z F3b (poloviční váha); délka měření a kritéria potvrzeny podle tabulky síly testu.
*Akceptace:* 48 h bez notebooku nezastaví predikce; replay a simulace nepíšou do `run_id = 'live'`.
**→ start měření vpřed (výchozí 90 dní).**

**F4 — střední smyčka.** Analogie, kalibrační poznámky, role champion/challenger/control, varianty promptu, týdenní Optuna.
*Akceptace:* celý životní cyklus experimentu proběhne se záměrně špatným vyzyvatelem a brána ho zamítne.

**F5 — zpoždění, geografie, lokální trhy.** `latency_stats`, profily odezvy, `lang_bridge`, odvozené instrumenty, `closed_carry`, geo rysy v M1.
*Akceptace:* heatmapa skupina zdrojů × venue; mediány ja→en a zh→en s n; vyhodnocený model otevíracího gapu.

**F6 — pomalá smyčka (LoRA) + M2.** Jen po splnění podmínek z kap. 14 a kritérií z kap. 15.

**F7 — výstupy.** Denní digest (nejsilnější signály, největší omyly, pohyby v žebříčku zdrojů), REST `/forecast`, `/sources`, `/latency`. UI je samostatný plán.

## 18. Provoz

```
tradingbot/
  cmd/{fetch-news,fetch-prices,fetch-calendar,orchestrator,api,tb,tb-guard}/
  internal/{store,queue,feeds/{rss,gdelt},providers/{dukascopy,oanda,goldapi,twelvedata},
            sessions,labels,cluster}/
  migrations/   queries/                       # golang-migrate, sqlc
  py/{analyst,embed,critic,critic/sim,baselines,akshare_sidecar,lora}/
  # cmd/tb: provozní příkazy vč. `tb replay` (kap. 16)
  config/{sources,instruments,venues,keywords,holidays_override,theta_init}.yaml
  config/prompts/
  deploy/docker-compose.yml
  deploy/notebook/                             # systemd jednotky a drop-in konfigurace (níže)
  dashboards/grafana/
  docs/DECISIONS.md
```

- **Alerty (Grafana, volitelně přes PromoClown):** feed mlčí > 3× interval; díra v cenách > 5 min v otevřené seanci; nevalidní JSON > 5 %; fronta > 10 min; heartbeat notebooku chybí > 10 min (níže); rozjezd hodin > 1 s.
- **Verzování:** každá predikce nese `run_id`, `model_version`, `adapter_version`, `prompt_version`, `context_pack_version`, `theta_version`.
- **Právo a licence:** jen interní analýza; respektuj robots.txt a podmínky zdrojů; plný text ukládej jen tam, kde to `license_note` dovoluje; benchmarky (LBMA) a texty článků nikam nepublikuj.
- **Objem (odhad):** tisíce článků denně po ingestu, stovky po prefilteru → pro Spark malá zátěž; přesná čísla doplní F1.

### Notebook jako stálý worker (Linux Mint, NVIDIA)

Cíl: běží 24/7 bez obsluhy; co spadne, vrátí se samo; co se nevrátí, o tom přijde zpráva do 10 minut i s důvodem; dovnitř vedou dvě nezávislé cesty.

Vše je deklarativní v `deploy/notebook/` (systemd jednotky a drop-in konfigurace). `tb notebook install` (Go, jednou se sudo) je nakopíruje a zapne; `tb doctor notebook` zkontroluje každý bod níže a vypíše prošel / neprošel. Žádné bash skripty.

| Vrstva | Opatření | Proti čemu |
|---|---|---|
| Přístup 1 | Tailscale jako systémová služba, `tailscale set --ssh`; v admin konzoli vypnout expiraci klíče tohoto stroje (jednodušší než tag; s tagem je potřeba doplnit pravidlo SSH v ACL); MagicDNS jméno v konfiguraci | klíč uzlu jinak po 180 dnech vyprší a stroj zmizí z tailnetu |
| Přístup 2 | OpenSSH na LAN jen s klíči, pevná DHCP rezervace na routeru | výpadek nebo rozbitá aktualizace Tailscale |
| Spánek | logind drop-in: `HandleLidSwitch=ignore`, `HandleLidSwitchExternalPower=ignore`, `HandleLidSwitchDocked=ignore`, `IdleAction=ignore`; `systemctl mask sleep.target suspend.target hibernate.target hybrid-sleep.target` | zavřené víko nebo nečinnost stroj uspí |
| Síť | ethernet, pokud to jde; u Wi-Fi vypnout úsporný režim (`wifi.powersave = 2` v NetworkManageru) | Wi-Fi po hodinách tiše odpadne |
| Paměť | `earlyoom`; worker má `MemoryMax=75%`; `sshd` a `tailscaled` mají `OOMScoreAdjust=-900` | zamrznutí ve swapu: stroj žije, ale nejde se přihlásit |
| Zatuhnutí | hardwarový watchdog přes systemd: `RuntimeWatchdogSec=30s`, `RebootWatchdogSec=10min`; sysctl `kernel.panic=10` | zaseknuté jádro nebo ovladač GPU → stroj se sám restartuje |
| Disk | journald `Storage=persistent`, `SystemMaxUse=1G`; drží se posledních 5 checkpointů | plný disk |
| Čas | `systemd-timesyncd` nebo chrony zapnuté | rozjeté hodiny kazí časy v datech |
| Aktualizace | automatické aktualizace jádra a ovladače NVIDIA vypnout (`apt-mark hold`; názvy balíčků **OVĚŘIT**); ostatní bezpečnostní aktualizace bez automatického restartu; údržba ručně 1× měsíčně: snapshot Timeshift → aktualizace → restart → `tb doctor notebook` | nové jádro bez modulu NVIDIA = stroj naběhne bez GPU |
| Služba | `tb-critic.service` jako systémová jednotka (ne autostart plochy): `Restart=always`, `RestartSec=15`, `WatchdogSec=120` + `sd_notify` z hlavní smyčky, `ExecStartPre=tb doctor gpu`; Python přes `uv` s uzamčenými verzemi, bez Dockeru | pád nebo zaseknutí workera; závislost na přihlášeném uživateli |
| Úlohy | úloha se pronajímá přes `api` s vypršením; checkpoint každých 10 min; výsledek se zapisuje idempotentně | restart uprostřed tréninku |
| Oprávnění | token workera má jen práva workera; v Tailscale ACL smí notebook jen na `api` | únik tokenu ze stroje, který leží doma na stole |

**Hlídač `tb-guard`** (Go binárka, systemd timer po 1 min):

- **Síť:** brána, `api` na JODA, stav `tailscaled`. 5 min bez spojení → restart NetworkManageru a `tailscaled`; 30 min → restart stroje.
- **GPU:** `nvidia-smi` neodpoví do 10 s nebo jádro hlásí chybu Xid → restart workera; GPU zmizela ze sběrnice → restart stroje.
- **Teplota:** GPU nad 85 °C déle než 5 min → worker pozastaví trénink (kontroluje mezi dávkami) a pokračuje pod 75 °C.
- **Napájení:** běh na baterii → alert; pod 20 % → worker uloží checkpoint a zastaví se.
- **Pojistka:** nejvýš 3 vynucené restarty stroje za 24 h (počitadlo na disku); pak už jen hlásí.

**Heartbeat a zpráva o minulém běhu:**

- `tb-guard` posílá každých 60 s `POST /heartbeat` → `worker_heartbeats`: uptime, RAM, disk, GPU (teplota, paměť, vytížení), stav služby, poslední úloha, stav Tailscale, napájení, počitadlo restartů, výsledek posledního `tb doctor`.
- Hlídá to JODA, ne notebook: heartbeat chybí > 10 min → zpráva (PromoClown); opakovat po 2 h.
- Po každém startu pošle **zprávu o minulém běhu** (`boot_report`): jestli skončil čistě, posledních 50 chybových řádků předchozího bootu (`journalctl -b -1 -p err`) a obsah pstore, pokud je. Tak je vidět, proč stroj spadl, i když se k němu nešlo připojit.
- Grafana čte `worker_heartbeats` přímo z Postgresu; žádný další exportér.

**Co musí udělat Ol1n u stroje (jednou):**

1. Tailscale: přihlásit stroj a v admin konzoli mu vypnout expiraci klíče.
2. BIOS: zapnutí po obnovení napájení a Wake-on-LAN, pokud je má; ověřit, že watchdog není v BIOSu zakázaný.
3. Šifrování disku: pokud je systém na LUKS, restart bez obsluhy uvízne na hesle → odemykání přes TPM, nebo tento stroj nešifrovat.
4. Baterie: limit nabíjení 60–80 %, pokud to model umí (`charge_control_end_threshold` nebo TLP). Trvale plná baterie na síti rychle stárne; zároveň slouží jako záložní zdroj.
5. Chlazení: podložka a volný výdech; po týdnu zkontrolovat teploty v Grafaně.

**Limity:**

- Hardwarový watchdog na notebooku být nemusí (ukáže `wdctl`). Bez něj `softdog`: zachytí zaseknutý userspace, ale ne tvrdě zamrzlé jádro.
- Notebook má baterii, takže chytrá zásuvka ho nerestartuje. Poslední záchrana: Wake-on-LAN z JODA (`tb notebook wake`), jinak tlačítko; volitelně KVM přes IP nebo Intel AMT, pokud ho stroj má.
- Pipeline na notebooku nestojí (kap. 3); výpadek zpozdí jen trénink.

**Zkoušky obnovy** (akceptace F0; každou provést a výsledek zapsat):

| Zkouška | Očekávání |
|---|---|
| `kill -9` workera | do 30 s běží znovu, úloha pokračuje z checkpointu |
| zmrazení workera (`SIGSTOP`) | restart do `WatchdogSec` |
| odpojení sítě na 10 min | po připojení se sám vrátí Tailscale i heartbeat |
| vynucená panika jádra (`echo c > /proc/sysrq-trigger`) | stroj se sám restartuje, do 5 min heartbeat se zprávou o minulém běhu |
| zavření víka | běží dál |
| restart bez přihlášení uživatele | služby běží |
| vypnutí stroje | zpráva do 10 min; Wake-on-LAN ho probudí, pokud je |
| odpojení napájení | alert „na baterii" |

**Spark:** `tb-guard`, heartbeat a zpráva o minulém běhu nejsou vázané na notebook a jdou nasadit i tam. Nejdřív ale ze zprávy o minulém běhu zjistit, proč Spark padá; oprava je mimo rozsah tohoto plánu.

## 19. Rizika a co v zadání chybělo

1. **Baseline a definice úspěchu** — bez nich nejde říct, jestli to funguje (kap. 15).
2. **Překvapení vs. očekávání** — trh hýbe odchylka od konsenzu, ne zpráva sama; proto kalendář s konsenzem a pole `surprise`, `priced_in`.
3. **Deduplikace** — jedna událost = stovky článků; bez clusterů se signál násobí.
4. **Články „po bitvě"** — texty vysvětlující proběhlý pohyb vypadají přesně; proto `is_post_hoc`, `pre_z_60m`, `lead_score`.
5. **Přisouzení** — v jednom okně působí víc zpráv; proto `clean_weight` a makro stav jako vstup.
6. **Únik informací** — LLM si pamatuje minulost; hodnotit jen data po cutoffu a jen vpřed.
7. **Šum labelů a přeučení smyčky** — jedna zpráva vysvětlí malou část pohybu; proto hierarchické sdílení, brány, zmrazená kontrola, měkké cíle pro LoRA.
8. **Specifika trhů** — CNY je řízený (fixing, pásmo ±2 %), u JPY hrozí intervence, zlato má lokální prémie; svátky a víkendové gapy.
9. **Normalizace volatilitou a režimy** — stejná zpráva má jiný dopad v klidu a v bouři.
10. **Možnost „nic"** — většina článků cenou nehne; model se musí umět zdržet.
11. **Náklady** — i bez obchodování počítat papírové P&L po spreadu, jinak signál nemá ekonomický smysl.
12. **Další vstupy** — výnosy dluhopisů, dolarový index, VIX, ropa; jinak se jejich vliv připíše zprávám.
13. **Časová razítka** — přesnost `published_at` rozhoduje o celé mapě zpoždění.
14. **Provoz** — tichá smrt feedu, synchronizace hodin, reprodukovatelnost, výpadek notebooku.
15. **Licence** — podmínky zpravodajských webů a benchmarků.
16. **Čas** — statisticky průkazný výsledek trvá měsíce; LoRA reálně po půl roce a déle. Kolik přesně, řekne tabulka síly testu ze simulace (kap. 16).
17. **Ověření před laděním** — bez simulace se známou pravdou nejde poznat, jestli smyčka ladí signál, nebo šum; bez replaye se první chyby pipeline najdou až po týdnech živého běhu.
18. **Přeučení na minulost** — každé další ladění na stejném historickém okně zlepší čísla, ale ne budoucnost; proto dev / holdout a holdout jen jednou.
19. **Práce pro malý model od začátku** — Kritik má co dělat až s vyhodnocenými predikcemi; do té doby notebook počítá baseline z cen a tónu článků.
20. **Notebook jako server** — víko, uspání, expirace klíče Tailscale, aktualizace jádra bez modulu NVIDIA, šifrovaný disk, zamrznutí ve swapu, baterie; proto hlídači, heartbeat a zkoušky obnovy (kap. 18).

## 20. Otevřené otázky (výchozí hodnota platí, dokud Ol1n neřekne jinak)

| # | Otázka | Výchozí |
|---|---|---|
| 1 | Který model na Sparku je `analyst`? | největší instrukční model, který tam běží; požadavky: JA/ZH, strukturovaný výstup, známý cutoff, otevřené váhy vhodné pro QLoRA na Sparku |
| 2 | Je k dispozici OANDA practice účet s v20 API? | ne → Dukascopy + gold-api + Twelve Data |
| 3 | Notebook: OS, typ GPU, běží stále? | **Zodpovězeno:** Linux Mint, běžná NVIDIA karta, poběží stále → provoz podle kap. 18. U stroje zbývá ověřit: BIOS (zapnutí po výpadku, Wake-on-LAN, watchdog), šifrování disku, limit nabíjení baterie |
| 4 | Rozpočet na data? | 0 Kč; první kandidáti: živý FX feed, real-time squawk |
| 5 | Juan: onshore nebo offshore? | `USDCNH` hlavní, `USDCNY` jako fixing + close |
| 6 | Výstup pro člověka? | Grafana + denní digest do DB (F7) |
| 7 | Jak dlouho držet plné texty? | 12 měsíců |
| 8 | Předem zvolené kombinace pro kritéria úspěchu? | {USDJPY, XAUUSD} × {1 h, 1 den} |
| 9 | Jaký je cutoff trénovacích dat modelu `analyst`? | z karty modelu; když ho neuvádí, ber datum vydání modelu |
| 10 | Jak dlouhé okno pro replay (S2)? | od cutoffu + 30 dní do dneška; když je čisté okno kratší než 60 dní, S2 slouží jen jako funkční test a holdout se nevyhodnocuje |
| 11 | Pustit i „stroj času" se starším modelem? | ne; až když S1 a S2 projdou a bude chuť testovat smyčky přes delší období |

## 21. Zdroje a podklady

- Tailscale: expirace klíče https://tailscale.com/kb/1028/key-expiry · instalace na Linuxu a Tailscale SSH https://tailscale.com/docs/install/linux
- Watchdog přes systemd: https://0pointer.de/blog/projects/watchdog.html · https://www.dell.com/support/kbdoc/en-us/000146106/using-systemd-for-automated-system-recovery
- GDELT DOC 2.0: https://blog.gdeltproject.org/gdelt-doc-2-0-api-debuts/ · časový dosah režimů: https://blog.gdeltproject.org/doc-2-0-updates-1-5-year-searching-and-updated-mobile-interface/
- ALFRED (data tak, jak byla známá k danému dni): https://alfred.stlouisfed.org/ · API: https://fred.stlouisfed.org/docs/api/fred/realtime_period.html
- Chronologicky konzistentní modely (ChronoGPT): https://huggingface.co/manelalab/chrono-gpt-v1-20221231 · https://arxiv.org/abs/2510.11677v1
- Fed RSS: https://www.federalreserve.gov/feeds · BoJ RSS: https://www.boj.or.jp/en/rss/whatsnew.xml · BIS RSS: https://www.bis.org/rss/index.htm
- OANDA v20: https://developer.oanda.com/rest-live-v20/introduction/ · pricing stream: https://developer.oanda.com/rest-live-v20/pricing-ep
- Dukascopy historická data: https://www.dukascopy.com/swiss/english/marketwatch/historical/ · Go klient: https://github.com/Adyzng/go-duka
- gold-api.com (přehled): https://goldprice.dev/comparison/gold-api-com-review · Twelve Data ceník: https://twelvedata.com/pricing
- SGE benchmark: https://www.kitco.com/shanghai-gold-fix/ · SGE produkty a seance: https://en.sge.com.cn/eng_trading_ProductsIntroduce
- CFETS obchodní hodiny: https://www.chinamoney.com.cn/english/rarfmrrudrgl/20221230/2526819.html
- Struktura trhu se zlatem (WGC): https://www.gold.org/what-we-do/gold-market-structure/global-gold-market
- vLLM strukturované výstupy: https://docs.vllm.ai/en/stable/features/structured_outputs/
- Rychlost reakce FX na zprávy: Andersen, Bollerslev, Diebold, Vega — https://www.nber.org/system/files/working_papers/w8959/w8959.pdf
- Look-ahead bias u LLM: https://arxiv.org/abs/2605.24564 · https://arxiv.org/abs/2512.23847 · https://arxiv.org/html/2502.21206v3
- LLM + zprávy pro kurz EUR/USD: https://arxiv.org/abs/2408.13214
