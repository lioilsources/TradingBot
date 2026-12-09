# Notebook jako stálý worker (Linux Mint, NVIDIA)

Deklarativní konfigurace podle plánu kap. 18. Soubory zde nakopíruje a zapne
`sudo tb notebook install` (Go, idempotentní, `--dry-run` vypíše každý krok);
stav zkontroluje `tb doctor notebook`. Žádné bash skripty.

## Co se kam instaluje

| Soubor | Cíl | Účel |
|---|---|---|
| `tb-critic.service` | `/etc/systemd/system/` | worker: `Type=notify`, `WatchdogSec=120`, `Restart=always`, `MemoryMax=75%`, `ExecStartPre=tb doctor gpu` |
| — (generuje install) | `/etc/systemd/system/tb-critic.service.d/10-local.conf` | `User=`, `WorkingDirectory=` tohoto stroje (`--user`, `--repo`) |
| `tb-guard.service`, `tb-guard.timer` | `/etc/systemd/system/` | hlídač po 1 min, jako root |
| `logind-tradingbot.conf` | `/etc/systemd/logind.conf.d/tradingbot.conf` | víko a nečinnost nic nedělají |
| `mask-units.txt` | — | seznam pro `systemctl mask` (sleep, suspend, hibernate, hybrid-sleep) |
| `ssh-oom.conf`, `tailscaled-oom.conf` | `/etc/systemd/system/{ssh,tailscaled}.service.d/` | `OOMScoreAdjust=-900` |
| `system-watchdog.conf` | `/etc/systemd/system.conf.d/` | `RuntimeWatchdogSec=30s`, `RebootWatchdogSec=10min` |
| `softdog.conf` | `/etc/modules-load.d/` | jen když chybí `/dev/watchdog*` |
| `sysctl-tradingbot.conf` | `/etc/sysctl.d/90-tradingbot.conf` | `kernel.panic=10`, `kernel.panic_on_oops=1` |
| `journald-tradingbot.conf` | `/etc/systemd/journald.conf.d/` | `Storage=persistent`, `SystemMaxUse=1G` |
| `nm-wifi-powersave.conf` | `/etc/NetworkManager/conf.d/` | `wifi.powersave = 2` |
| `earlyoom` | `/etc/default/earlyoom` | earlyoom (install ho doinstaluje přes apt) |
| `unattended-upgrades-tradingbot.conf` | `/etc/apt/apt.conf.d/51tradingbot-unattended-upgrades` | bez jádra a NVIDIA, bez automatického restartu |
| `worker.env.example` | `/etc/tradingbot/worker.env` (jen když chybí, 0640) | `TB_API_URL`, `WORKER_TOKEN`, … |

Install dále: založí uživatele `tradingbot` (systémový, domov `/var/lib/tradingbot`),
adresáře `/var/lib/tradingbot` (stav hlídače, počitadlo restartů, fronta heartbeatů)
a `/var/lib/tradingbot/checkpoints`, zkopíruje `tb` a `tb-guard` do `/usr/local/bin`,
`daemon-reload`, maskuje spánek, zapne `earlyoom`, `tb-guard.timer` a `tb-critic.service`
(spustí ho, až je ve `worker.env` skutečný token) a dá `apt-mark hold` na balíčky jádra a NVIDIA.

## Postup instalace

1. Repo na stroj, např. `/opt/tradingbot`; sestavit `go build -o bin/ ./cmd/tb ./cmd/tb-guard`.
2. `uv` do `/usr/local/bin/uv` (systémově, ne do domova uživatele), aby ho viděl `tradingbot`.
3. `sudo bin/tb notebook install --dry-run`, projít výpis, pak bez `--dry-run`.
4. Vyplnit `/etc/tradingbot/worker.env` (adresa API a token workera), `sudo systemctl start tb-critic`.
5. Restart stroje (projeví se logind a `OOMScoreAdjust`), pak `tb doctor notebook`.

Worker běží jako `python -m critic.worker` přímo z venv `/var/lib/tradingbot/venv`;
závislosti podle `uv.lock` nainstaluje `ExecStartPre=uv sync --frozen`. Proč ne `uv run`:
`uv run` zůstává jako rodičovský proces, hlavní PID služby by byl `uv` a systemd by
s `NotifyAccess=main` odmítl `WATCHDOG=1` z Pythonu.

## Co musí udělat Ol1n u stroje (jednou)

- [ ] **Tailscale:** `sudo tailscale up`, `sudo tailscale set --ssh`; v admin konzoli u stroje
      *Disable key expiry* (doctor: `tailscale key expiry`).
- [ ] **OpenSSH:** jen klíče (`PasswordAuthentication no` v `/etc/ssh/sshd_config.d/`), pevná DHCP rezervace na routeru.
- [ ] **BIOS:** zapnutí po obnovení napájení, Wake-on-LAN (pokud je), watchdog nezakázaný.
      MAC adresu ethernetu zapsat do konfigurace JODY pro `tb notebook wake`.
- [ ] **Šifrování disku:** když je root na LUKS, restart bez obsluhy uvízne na hesle →
      odemykání přes TPM, nebo stroj nešifrovat (doctor: `disk encryption` WARN).
- [ ] **Baterie:** limit nabíjení 60–80 % (`charge_control_end_threshold`, BIOS nebo TLP)
      (doctor: `battery charge limit`).
- [ ] **Chlazení:** podložka, volný výdech; po týdnu zkontrolovat teploty v Grafaně.
- [ ] **Mint Update Manager:** vypnout automatické aktualizace jádra a ovladačů;
      `apt-mark hold` respektuje i mintupdate.

## Výběr balíčků pro `apt-mark hold`

Skutečný seznam se nebere odsud, ale z nainstalovaných balíčků (`dpkg-query`);
stejný vzor používá install i doctor (`holdPattern` v `internal/notebook/install.go`):

- **Jádro (Ubuntu 24.04 / Mint 22):** metabalíčky `linux-generic`, `linux-image-generic`,
  `linux-headers-generic` a jejich HWE varianty `…-hwe-24.04` (Mint 22 výchozí HWE).
  Konkrétní `linux-image-6.x.y-NN-generic` se nedrží: nové jádro přichází jen přes metabalíček,
  takže hold metabalíčku stačí a staré jádro zůstává ke spuštění.
- **Předpřipravené moduly NVIDIA:** `linux-modules-nvidia-<verze>-generic[-hwe-24.04]`,
  `linux-objects-nvidia-*`, `linux-signatures-nvidia-*`.
- **Ovladač NVIDIA:** všechny nainstalované `nvidia-*` a `libnvidia-*` (např. `nvidia-driver-550`,
  `nvidia-dkms-550`, `nvidia-utils-550`, `libnvidia-compute-550`). Drží se všechny, ne jen
  metabalíček: bodová aktualizace stejné větve (550.x → 550.y) jinak rozbije shodu
  knihovny a modulu jádra („Driver/library version mismatch“) až do restartu.

Ověřit na stroji: `dpkg-query -W 'linux-*generic*' 'nvidia-*' 'libnvidia-*'` a `apt-mark showhold`.
Ruční údržba 1× měsíčně: snapshot Timeshift → `apt-mark unhold …` → aktualizace →
restart → `tb doctor notebook` → `sudo tb notebook install` (znovu podrží).

## Limity

- Hardwarový watchdog být nemusí (`wdctl`); pak `softdog` zachytí zaseklý userspace, ne zamrzlé jádro.
- Baterie = chytrá zásuvka stroj nerestartuje; poslední záchrana je `tb notebook wake` z JODY, jinak tlačítko.
- Hlídač restartuje stroj nejvýš 3× za 24 h, pak už jen hlásí v heartbeatu.

## Zkoušky obnovy (akceptace F0)

Každou provést, výsledek zapsat sem a do `docs/DECISIONS.md`.

| Zkouška | Očekávání | Datum | Výsledek |
|---|---|---|---|
| `kill -9` workera | do 30 s běží znovu, úloha pokračuje z checkpointu | | |
| zmrazení workera (`kill -STOP`) | restart do `WatchdogSec` (120 s) | | |
| odpojení sítě na 10 min | po připojení se sám vrátí Tailscale i heartbeat (fronta se odešle) | | |
| vynucená panika (`echo c > /proc/sysrq-trigger`) | stroj se sám restartuje, do 5 min heartbeat s `boot_report` | | |
| zavření víka | běží dál | | |
| restart bez přihlášení uživatele | služby běží | | |
| vypnutí stroje | zpráva do 10 min; Wake-on-LAN ho probudí, pokud je | | |
| odpojení napájení | alert „on battery“ v heartbeatu | | |
