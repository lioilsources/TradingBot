# Rozhodnutí a výsledky OVĚŘIT

Záznamy podle plánu (`Prompts/00-TRADINGBOT_PLAN.md`): každé OVĚŘIT s hodnotou, zdrojem a datem; rozhodnutí během implementace. Nejnovější nahoře v rámci sekce.

## OVĚŘIT — ceny (2026-12-09)

- **Dukascopy symboly a měřítko** (hodina 2026-12-01 10h UTC): `USDJPY` ×0,001 → 159,766; `USDCNH` ×0,00001 → 6,66284; `XAUUSD` ×0,001 → 3646,1; `XAGUSD` ×0,001 → 43,99; `XPTCMDUSD` ×0,001 → 1309,3; `XPDCMDUSD` ×0,001 → 892,1. Kovy sedí s gold-api. Datafeed často vrací přechodné 503 → klient opakuje s backoffem 2–64 s a stahuje sekvenčně s pauzou 0,5 s.
- **Tržní hodiny 24x5:** FX ne 17:00 – pá 17:00 New York (v UTC se hranice mění s letním časem). Spotové kovy mají navíc denní pauzu 17:00–18:00 NY (v datech žádné ticky). Implementace `internal/providers/markethours.go`; svátky zatím ne (přijdou s F2 přes `internal/sessions`).
- **gold-api.com** (2026-12-08): `GET /price/XAG` → `{"currency","name","price","symbol","updatedAt",…}`; minuta baru podle `updatedAt`.
- **OANDA practice, Twelve Data:** bez tokenu neověřeno naživo; fixture podle dokumentace. OANDA practice pro CZ rezidenta: Olin účet nemá; EU klienty vede OANDA TMS Brokers, kde v20 API podle dostupných zdrojů není → **zatím bez OANDA**: Dukascopy + gold-api + Twelve Data (free klíč).

## OVĚŘIT — trhy a kalendáře (2026-12-09)

- **SGE:** den 09:00–15:30 bez polední pauzy (zrušena 2019-06-10), noc 20:00–02:30; pondělní noční seance začíná v pátek; před každým svátkem noční seance odpadá. Zdroj: en.sge.com.cn/eng_trading_ProductsIntroduce, sge.com.cn/cpfw/byjq. *Plán uváděl polední pauzu 11:30–13:30 — neplatí.*
- **SHFE AU/AG:** 09:00–10:15, 10:30–11:30, 13:30–15:00, noc 21:00–02:30. Pravidla SHFE (shfe.com.cn, 2025-12-31) potvrzují denní bloky a noční obchod; pauza 10:15–10:30 a časy noci jen ze sekundárních zdrojů.
- **OSE zlato:** den 08:45–15:45, noc 17:00–06:00; obchoduje i o japonských svátcích, zavřeno jen 1.–3. 1., 31. 12. a v testech BCP (2026-11-23, 2027-09-20). Zdroj: jpx.co.jp (gold-standard-futures, holidaytrading). → pro OSE se nepoužívá kalendář XTKS.
- **MCX:** 09:00–23:30 v době US letního času, jinak 23:55. Zdroj jen brokerský výtah oběžníku (icicidirect, 2026-03).
- **CFETS:** 09:30–03:00 bez přestávky od 2023-01-03 (chinamoney.com.cn, 2022-12-30); o pracovních víkendech se neobchoduje.
- **COMEX:** ne–pá 18:00–17:00 ET s hodinovou pauzou (cmegroup.com contract specs); `half_close` 13:30 přibližně.
- **ForexFactory:** `https://nfs.faireconomy.media/ff_calendar_thisweek.json` funguje; pole title, country (kód měny), date, impact, forecast, previous; **actual chybí** (jak plán předpokládal).
- **exchange_calendars:** existují XSHG, XTKS, XLON, CMES, XNYS, XBOM. Pro MCX je XBOM jen náhrada; SGE, SHFE, XNSE v knihovně nejsou → ruční `config/holidays_override.yaml`.
- **Svátky CN 2026:** news.cn 2025-11-04 (přetisk oznámení Státní rady) a oznámení SGE. **2027:** gov.cn 2026-11 (oficiální); oznámení burz zatím nejsou → uzavírky a dny bez noční seance jsou `provisional`.
- **Svátky JP:** jpx.co.jp/corporate/about-jpx/calendar.

## OVĚŘIT — fixingy (2026-12-09)

- **PBoC CCPR:** POST `https://www.chinamoney.com.cn/ags/ms/cm-u-bk-ccpr/CcprHisNew` (startDate, endDate, currency=USD/CNY) funguje. Stahuje se denně od 09:16 Šanghaj s opakováním do 12:00, po startu 14 dní zpět.
- **Onshore close 16:30 (`USDCNY_CLOSE`):** volný zdroj nenalezen → zatím se nestahuje. **Otevřené.**
- **LBMA:** `prices.lbma.org.uk/json/*.json` existuje, ale robotům vrací 403 (Cloudflare). Fetcher je vypnutý (`LBMA_JSON=1` ho zapne), formát neověřen. Alternativa z plánu: metals.dev (free 100 dotazů/měs.). **Olin 2026-12-09: LBMA i onshore CNY close 16:30 zatím vynechány.**
- **SGE benchmark:** přes AKShare sidecar (`spot_golden_benchmark_sge`), od 14:30 Šanghaj, po startu 7 dní zpět. Časy 10:15/14:15 přebrány z plánu, znovu neověřeny.

## OVĚŘIT — zprávy (2026-12-09)

- **Zdroje:** 58 RSS ověřeno, 57 zapnuto (tier A 23: 19 en, 4 ja; tier B 35: 22 en, 9 ja, 4 zh) + 6 čínských linek přes AKShare. 21 zdrojů `paywalled` (jen titulek + perex), mj. BEA a TreasuryDirect (robots.txt zakazuje `/`).
- **Bez funkčního RSS:** PBoC, SAFE, NBS, chinamoney, SGE, LBMA, CME notices, Kitco, Kyodo, Yicai, Caixin (403), China Daily; 403: CFTC, IMF; mrtvé: US Treasury press feed, Xinhua (zamrzlé 2017/18), staré NHK www3 (nahrazeno news.web.nhk). Mining.com vypnutý (CloudFront 403 pro ne-prohlížečový UA). → PBoC/SAFE/SGE/LBMA/CME/Kitco potřebují HTML scraper (`fetch_kind: html`), zatím nepokryto.
- **GDELT DOC 2.0:** JSON `{"articles":[{url,title,seendate "20261208T171500Z",domain,language,sourcecountry}]}`, prázdný výsledek `{}`. 429 i chyby dotazu chodí jako plain text (chyby s HTTP 200). Skutečný limit je přísnější než 1 dotaz / 5 s → klient drží ≥ 6 s a po 429 čeká 1 min. Dotazy jen v japonštině/čínštině vracely `{}` (GDELT páruje na strojový překlad) → dotazy kombinují anglická a nativní klíčová slova, jazyk dělí `sourcelang:`.
- **AKShare:** funkce `stock_info_global_*` z plánu jsou přejmenované na `stock_news_global_{cls,sina,em,ths,futu}`; přidána `futures_news_shmet` (kovy). Sloupce 标题/内容/发布时间 (cls má zvlášť 发布日期, sina jen 时间/内容). Zdroj: akshare main na GitHubu.
- **AKShare (sidecar, akshare 1.20.75):** staré názvy `stock_info_global_*` sidecar přijímá jako alias. `_futu`/`_ths` formátují čas v lokální zóně procesu → kontejner má `TZ=Asia/Shanghai`. `spot_quotations_sge` zanikla → `spot_realtime_sge(symbol)` (čas jen HH:MM). `spot_golden_benchmark_sge()` nebere datum a vrací celou historii, filtruje sidecar.
- **Model `BASE_SENT`:** `cardiffnlp/twitter-xlm-roberta-base-sentiment` (revize `f2f1202b`): XLM-R base 278 M, 100 jazyků vč. ja/zh, krátké texty, fp16 se vejde do 4 GB. `tabularisai` zamítnut (cc-by-nc, syntetické labely).
- **torch na notebooku:** z indexu PyTorch cu126; PyPI wheel je CUDA 13 bez podpory Pascalu.
- **exchange_calendars 4.13.4:** XSHG má svátky jen do 2026; rok 2027 `holidays_refresh` přeskočí (`skipped`) → pokrýt v `holidays_override.yaml`.

## Rozhodnutí F0

- **2026-12-09 — Jeden Postgres pro projekt na JODĚ** (`pgvector/pgvector:pg17`, port 5435 jen na LAN, `shared_buffers=128MB`, `mem_limit 512m`; JODA má volných ~700 MB). Go binárky se kompilují na M2 (`tb deploy`) a běží v `alpine` s připojeným `bin/`, JODA nic nekompiluje. Data na ZFS datasetu `pool/tradingbot`, až ho Olin vytvoří (`TB_DATA_DIR`).
- **2026-12-09 — Rozměr embeddingu neurčen** → sloupce `vector` bez dimenze; index přidá migrace v F1 po volbě modelu `embed`.
- **2026-12-09 — Periodické joby bez stavu:** každý interval má `dedup_key` (`internal/schedule`), opakované zařazení v témže intervalu nic neudělá.
- **2026-12-09 — Alerty** z orchestratoru na `ALERT_WEBHOOK_URL` (`{"text"}`), opakování po 2 h, hlášení zotavení. Díra v cenách se hlídá na živých poskytovatelích (gold-api/OANDA), ne na Dukascopy (zpoždění ~1 h je záměr).
- **2026-12-09 — tb-critic bez `uv run` v ExecStart:** `uv run` zůstává rodičem a `NotifyAccess=main` by odmítl WATCHDOG z Pythonu → `ExecStartPre=uv sync`, `ExecStart=<venv>/bin/python -m critic.worker`.
- **2026-12-09 — Akceptace pokrytí cen a palladium:** `XPDCMDUSD` (a nejspíš `XPTCMDUSD`) má v Dukascopy řídké minuty (24–57/60 za hodinu) → kritérium „≥ 99 % minutových barů“ u nich nesplnitelné. **Rozhodl Olin 2026-12-09:** Pt/Pd se měří po hodinách (≥ 99 % otevřených hodin s aspoň jedním barem; `coverage: hourly` v `instruments.yaml`), ostatní ≥ 99 % minut.
- **BASE_PRICE horizonty** se do F2 počítají v pozorovaných 1m barech (náhrada tržního času); walk-forward foldy se trénují warm-start kvůli času notebooku.
- **BASE_SENT bez jobu** bere články za `TB_SENT_LOOKBACK_DAYS` (výchozí 30) — server nemá kurzor.
- **2026-12-09 — Dukascopy throttluje:** po startu backfillu (2 požadavky/s) vrací `datafeed.dukascopy.com` pro IP JODY 429 bez `Retry-After`; limity nezveřejňuje, hromadná data nabízí jen přes AWS S3 requester-pays (placené, rozhodnutí Olina). Klient: 1 požadavek za 3 s, po 429 pauza 5 min → backfill 2 let ≈ 2–3 dny.
- **2026-12-09 — Nasazeno na JODU** (`tb deploy`): data zatím v `~/deploy/TradingBot/data`, dokud Olin nevytvoří `pool/tradingbot`. Notebook ještě není → `holidays_refresh`, `train_base_price`, `score_sentiment` čekají a alert fronty je hlásí. Alerty: Tsumiki ani PromoClown obecný webhook nemají → orchestrator umí přímo Telegram Bot API (`TELEGRAM_BOT_TOKEN`, `TELEGRAM_CHAT_ID`, doporučen vlastní bot); dokud nejsou vyplněné, alerty jen v logu.
- **2026-12-11 — Twelve Data aktivní** (klíč v `.env` na JODĚ); živé FX bez OANDA.
- **2026-12-19 — Trénink a sentiment na SPARKu místo notebooku. Rozhodl Olin** („2 b“). Worker běží jako dávka spark-brokeru (`mode: run`), ne jako stálá služba:
  - orchestrator v minutě :07 každé hodiny zkontroluje frontu; čekají-li `score_sentiment`, `train_base_price` nebo `holidays_refresh` a projekt `tradingbot` nemá v brokeru aktivní úlohu, zařadí jednu (`internal/spark`);
  - broker spustí na SPARKu `python -m critic.worker --drain --max-minutes 50`: worker oskóruje sentiment, odpracuje frontu, vypíše metriky a skončí;
  - broker chce aspoň jednu svou službu, dávka se proto veze se `tts` (je v profilech `comfy` i `llm`, nepřepíná profil); TradingBot sám potřebuje < 4 GB GPU. Při profilech `director`/`gemma`/`gptoss` dávka čeká;
  - priorita 10 (strop projektu 20), `resume: true` (checkpoint), `notify: false` (chyby broker hlásí stejně);
  - checkout na SPARKu: `~/Code/TradingBot` (veřejné repo), `uv` i jeho cache, Python, HF modely a `worker.env` v gitignorovaném `run/` (vzor `deploy/spark/worker.env.example`);
  - torch na aarch64 (GB10) z indexu cu130, na x86_64 notebooku dál cu126; `uv.lock` je nově v repu.
  Zkoušky obnovy notebooku (kap. 18) tím odpadají; notebookové soubory zůstávají pro případný návrat.
- **2026-12-19 — Audit časů na 100 článcích dělá Olin** (rozhodl Olin, „3 b“).

## Zkoušky obnovy notebooku (kap. 18) — výsledky

| Zkouška | Datum | Výsledek |
|---|---|---|
| `kill -9` workera | — | čeká na instalaci |
| `SIGSTOP` workera | — | |
| odpojení sítě 10 min | — | |
| panika jádra | — | |
| zavření víka | — | |
| restart bez přihlášení | — | |
| vypnutí stroje | — | |
| odpojení napájení | — | |
