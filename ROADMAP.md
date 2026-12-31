# ROADMAP — TradingBot

Výzkumný pipeline zprávy → impact karta → predikce cen FX a drahých kovů → měření chyby; nikdy neobchoduje; Go + Postgres + Python.

Rozdíl mezi plánem a skutečným stavem k **31. 12. 2026**, ověřeno proti hlavní větvi repa. Co z repa ověřit nejde, je označené „neověřeno“.

## Stav

- Stav: aktivní (F0 nasazeno 2026-12-09)
- Poslední commit 2026-12-29

## Zbývá

- [ ] Akceptace F0: audit časů na 100 článcích (Olin), `BASE_PRICE` walk-forward a plnění `sent_score` (`docs/STATUS.md`)
- [ ] F1–F7 nezačaty; F1 potřebuje aliasy `analyst` a `embed` (`docs/STATUS.md`, `Prompts/00-TRADINGBOT_PLAN.md` kap. 17)
- [ ] První `tb migrate` proti živému Postgresu na JODĚ (`docs/STATUS.md`)

## Údržba

Po milníku odškrtni hotové, doplň nové a oprav datum. Podrobnosti patří do plánů, tady je jen výtah.
