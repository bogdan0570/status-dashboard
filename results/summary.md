# Rezumat experimente

## E1 Timp de detecție (prag 3)

| interval | n | DOWN medie ± σ (s) | min–max | RECOVERED medie ± σ (s) |
|---|---|---|---|---|
| 1 s | 10 | 2.42 ± 0.29 | 2.02–2.82 | 0.54 ± 0.31 |
| 2 s | 10 | 4.91 ± 0.72 | 4.13–6.01 | 0.85 ± 0.61 |
| 5 s | 10 | 12.15 ± 1.38 | 10.25–14.99 | 2.41 ± 1.46 |

## E2 Latență măsurată vs injectată (ms, medie ± σ)

| injectat | Redis | Nginx | Postgres |
|---|---|---|---|
| 0 | 8.8 ± 3.2 | 4.4 ± 2.5 | 19.6 ± 4.5 |
| 50 | 59.7 ± 3.6 | 58.1 ± 4.3 | 229.8 ± 5.3 |
| 100 | 112.6 ± 7.9 | 108.7 ± 3.8 | 438.1 ± 14.6 |
| 200 | 207.5 ± 2.2 | 206.0 ± 2.3 | 828.1 ± 4.5 |
| 400 | 412.1 ± 14.7 | 407.4 ± 4.2 | 1638.1 ± 9.2 |

Panta (ms măsurați în plus / ms injectat), regresie pe medii:
- Redis: 1.01 (bază la 0 ms: 8.8 ms)
- Nginx: 1.00 (bază la 0 ms: 4.4 ms)
- Postgres: 4.03 (bază la 0 ms: 19.6 ms)

## E3 Alarme false sub resetări aleatoare (Redis)

| resetări | verificări | eșuate | DOWN reale (prag 3) | prag 1 | prag 2 | prag 3 (sim.) | prag 4 |
|---|---|---|---|---|---|---|---|
| 10% | 100 | 5 | 0 | 5 | 0 | 0 | 0 |
| 30% | 100 | 26 | 1 | 21 | 3 | 1 | 1 |
| 50% | 100 | 44 | 3 | 26 | 13 | 3 | 1 |

## E4 Cost resurse (interval 1 s, ținte HTTP)

| ținte | CPU % | RSS MB | verificări/s |
|---|---|---|---|
| 3 | 0.55 | 11.7 | 2.9 |
| 50 | 2.29 | 13.9 | 49.7 |
| 200 | 7.29 | 16.8 | 199.6 |
| 500 | 15.63 | 24.2 | 496.9 |
