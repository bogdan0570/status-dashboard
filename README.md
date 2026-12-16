# Status Dashboard

Monitor de servicii scris în Go. Verifică periodic servicii **HTTP**, **PostgreSQL**, **Redis** și **ICMP (ping)**, afișează starea lor într-un dashboard web și trimite alerte pe **Discord** când un serviciu cade, își revine sau devine lent.

## Funcționalități

- Fiecare țintă este verificată în propria goroutină, pe propriul timer: o țintă lentă nu le întârzie pe celelalte.
- Verificări la nivel de protocol:
  - **HTTP:** status așteptat (implicit `200-399`) și text obligatoriu în pagină (opțional);
  - **Redis:** `PING`/`+PONG` direct pe TCP;
  - **PostgreSQL:** autentificare și ping;
  - **ping:** RTT mediu și pierdere de pachete.
- Alerte cu prag (3 eșecuri la rând): **DOWN** / **RECOVERED**, plus **SLOW** / **latență OK** când latența depășește `maxLatency`.
- Dashboard pe `http://localhost:8080`:
  - starea fiecărei ținte, istoric de latență și uptime;
  - adăugare, editare și ștergere de ținte;
  - schimbarea intervalului de verificare.
- Configurația se salvează în YAML, iar starea aplicației (istoric și alerte) în `data/state.json`, deci un restart continuă de la ultima salvare.

## Pornire rapidă

Cerințe: Go 1.25+ și Docker (pentru mediul de test).

```bash
docker compose up -d                 # nginx, redis, postgres în spatele Toxiproxy
cp .env.example .env                 # opțional: completați DISCORD_WEBHOOK_URL
set -a; source .env; set +a
go run ./cmd/server                  # se rulează din rădăcina proiectului
```

Apoi deschideți <http://localhost:8080>.

Construire executabil:

```bash
go build -trimpath -ldflags="-s -w" -o bin/status-dashboard ./cmd/server
```

Pe Linux, ping fără root necesită: `sudo sysctl -w net.ipv4.ping_group_range="0 2147483647"`.

## Configurare

| Fișier | Conținut |
|---|---|
| `internal/config/objects.yaml` | țintele: `name`, `type` (`http`/`postgres`/`redis`/`ping`), `address`, `timeout`, opțional `maxLatency`, `expectStatus`, `expectText` |
| `internal/config/config.yaml` | `interval` între verificări (implicit 20s) |
| `.env` | `DISCORD_WEBHOOK_URL` (nu se pune în git) |

## Scripturi

```bash
scripts/test.sh              # go vet + teste unitare (cu race detector)
scripts/test.sh integration  # teste de integrare pe serviciile reale, prin Toxiproxy
scripts/test.sh cover        # raport de acoperire: coverage/coverage.html
scripts/toxiproxy.sh status  # down|up|latency|timeout|reset|flaky|bandwidth|clear|heal
scripts/demo.sh 30           # scenariu de demo: defecte pe rând, apoi revenire
scripts/experiments.py all   # experimentele E1–E4 (~17 min), CSV în results/
scripts/compare_tools.py     # monitor vs curl / pg_isready / psql / ping
scripts/plot_results.py      # grafice în results/plots/ și results/summary.md
```

## Rezultate experimentale

În `results/` se află datele brute (CSV) și graficele:

- **E1:** timpul de detecție în funcție de interval;
- **E2:** latența măsurată vs latența injectată, per protocol;
- **E3:** alarmele false sub resetări aleatoare de conexiune;
- **E4:** consumul de CPU și memorie în funcție de numărul de ținte.

Rezumatul este în `results/summary.md`.

## Arhitectură

```
cmd/server/          main, scheduler (o goroutină per țintă), verificări, notificări Discord, salvare stare
internal/configstore configurație în memorie + scriere atomică în YAML + validare
internal/store       istoricul ultimelor 60 de verificări per țintă
internal/alerts      mașina de stări pentru alerte (DOWN/RECOVERED/SLOW/LATENCY OK)
internal/persist     salvarea/încărcarea stării în data/state.json
internal/web         API JSON + dashboard (HTML încorporat în binar)
```

## Securitate

- Serverul ascultă doar pe `127.0.0.1` și refuză cererile cu alt `Host` (protecție DNS rebinding).
- API-ul acceptă doar JSON, ceea ce blochează formularele trimise de pe alte site-uri.
- Parola Postgres este ascunsă în dashboard.
- Webhook-ul Discord se citește din variabila de mediu `DISCORD_WEBHOOK_URL`, nu din cod.
