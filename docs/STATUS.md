# Stav fází

Fáze podle kap. 17 plánu. Další fáze začíná až po splnění akceptace předchozí.

## F0 — data: nasazeno na JODĚ od 2026-12-09

| Část | Stav |
|---|---|
| Repo, compose, migrace, `Clock`, `run_id` | hotovo; CI test hodin `TestNoDirectWallClock` |
| `fetch-prices` (Dukascopy backfill 2 roky + hodinový přírůstek, gold-api 60 s, OANDA za přepínačem) | hotovo |
| `fetch-news` (57 RSS, 6 AKShare linek, 18 GDELT dotazů, plné texty) | hotovo |
| `fetch-calendar` (seance, svátky 2026–2027, FF kalendář, fixingy PBoC + SGE) | hotovo; LBMA a onshore close zatím vynechány |
| `api`, `orchestrator`, alerty, `tb` | hotovo |
| Notebook: `tb notebook install`, `tb doctor notebook`, `tb-guard`, heartbeat, boot report | hotovo, na Linuxu neověřeno |
| `BASE_PRICE`, `BASE_SENT`, `holidays_refresh`, AKShare sidecar (py) | hotovo, 36 testů; `BASE_PRICE` smoke na CPU, `BASE_SENT` a sidecar naživo nespuštěny |
| Grafana „Data“ | `dashboards/grafana/data.json` |

**Akceptace F0 — co zbývá (vše až po nasazení):**

- [x] 7 dní ≥ 99 % minutových barů v otevřených hodinách (Pt/Pd po hodinách) — `tb coverage` 2026-12-17: 99,82–100 %
- [x] ≥ 95 % feedů zdravých — `tb feeds` 2026-12-17: 63/63
- [ ] audit časů na 100 článcích, nesoulad < 5 % — `tb audit times > audit.csv`, ruční doplnění (dělá Olin)
- [x] CI test hodin prochází
- [ ] `BASE_PRICE` walk-forward za poslední rok; `sent_score` se plní
- [x] ~~`tb doctor notebook` bez chyb; zkoušky obnovy~~ — odpadá, trénink běží na SPARKu přes broker (Olin 2026-12-19)

**Neověřeno proti živému Postgresu:** migrace a SQL dotazy prošly jen `sqlc generate` (na M2 neběží Docker). První kontrola = `tb migrate` na JODĚ.

## F1–F7

Nezačaté; čekají na akceptaci F0 (F1 navíc potřebuje alias `analyst` a `embed` od Director session).
