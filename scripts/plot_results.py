#!/usr/bin/env python3
"""Face graficele și tabelul-rezumat din CSV-urile scrise de scripts/experiments.py.

    scripts/plot_results.py [--dir results]

Scrie results/plots/*.png și results/summary.md. Necesită matplotlib.
"""
import argparse
import csv
import os
import statistics as st
from collections import defaultdict

import matplotlib
matplotlib.use("Agg")
import matplotlib.pyplot as plt

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
BLUE, ORANGE, AQUA = "#257de0", "#f47230", "#00b894"   # categorical slots 1-3, fixed order
INK, MUTED, GRID = "#191919", "#666666", "#e6e6e6"
SERIES = {"Redis": BLUE, "Nginx": ORANGE, "Postgres": AQUA}

plt.rcParams.update({
    "font.family": "DejaVu Sans", "font.size": 9, "axes.edgecolor": MUTED,
    "axes.labelcolor": INK, "xtick.color": MUTED, "ytick.color": MUTED,
    "axes.spines.top": False, "axes.spines.right": False,
    "axes.grid": True, "grid.color": GRID, "grid.linewidth": 0.8, "axes.axisbelow": True,
    "legend.frameon": False,
})


def read(path):
    with open(path) as f:
        return list(csv.DictReader(f))


def save(fig, out, name):
    fig.savefig(os.path.join(out, name), dpi=200, bbox_inches="tight", facecolor="white")
    plt.close(fig)


def ms(xs):
    return st.mean(xs), (st.stdev(xs) if len(xs) > 1 else 0.0)


def detection(d, out, md):
    rows = read(os.path.join(d, "detection.csv"))
    by = defaultdict(lambda: {"detect": [], "recover": []})
    for r in rows:
        by[int(r["interval_s"])]["detect"].append(float(r["detect_s"]))
        by[int(r["interval_s"])]["recover"].append(float(r["recover_s"]))
    intervals = sorted(by)
    fig, axes = plt.subplots(1, 2, figsize=(8, 3.2))
    for ax, key, title, lo, hi in ((axes[0], "detect", "Defect → alertă DOWN", 2, 3),
                                   (axes[1], "recover", "Reparare → alertă RECOVERED", 0, 1)):
        for i, iv in enumerate(intervals):
            ax.fill_between([i - 0.3, i + 0.3], lo * iv, hi * iv, color=GRID, lw=0)
            ys = by[iv][key]
            xs = [i + (j - len(ys) / 2) * 0.03 for j in range(len(ys))]
            ax.scatter(xs, ys, s=22, color=BLUE, edgecolor="white", linewidth=0.8, zorder=3)
            m, _ = ms(ys)
            ax.plot([i - 0.25, i + 0.25], [m, m], color=INK, lw=2, zorder=4)
        ax.set_xticks(range(len(intervals)), [f"{iv} s" for iv in intervals])
        ax.set_xlabel("interval de verificare")
        ax.set_title(title, fontsize=9, color=INK, loc="left")
    axes[0].set_ylabel("timp (s)")
    fig.text(0.01, -0.04, "Puncte: rulări individuale. Linie neagră: media. Bandă gri: intervalul teoretic "
             "(2I…3I pentru DOWN cu prag 3; 0…I pentru RECOVERED).", fontsize=7.5, color=MUTED)
    save(fig, out, "detection.png")
    md.append("## E1 Timp de detecție (prag 3)\n\n| interval | n | DOWN medie ± σ (s) | min–max | RECOVERED medie ± σ (s) |\n|---|---|---|---|---|")
    for iv in intervals:
        dm, ds = ms(by[iv]["detect"]); rm, rs = ms(by[iv]["recover"])
        md.append(f"| {iv} s | {len(by[iv]['detect'])} | {dm:.2f} ± {ds:.2f} | "
                  f"{min(by[iv]['detect']):.2f}–{max(by[iv]['detect']):.2f} | {rm:.2f} ± {rs:.2f} |")


def latency(d, out, md):
    rows = read(os.path.join(d, "latency.csv"))
    by = defaultdict(list)
    for r in rows:
        if r["up"] == "1":
            by[(r["target"], int(r["injected_ms"]))].append(float(r["measured_ms"]))
    levels = sorted({k[1] for k in by})
    fig, ax = plt.subplots(figsize=(6.5, 3.6))
    ax.plot([0, max(levels)], [0, max(levels)], color=MUTED, lw=1, ls="--")
    ax.text(max(levels) * 0.97, max(levels) * 0.72, "y = x", color=MUTED, fontsize=7.5, ha="right")
    for name, color in SERIES.items():
        pts = [(L, *ms(by[(name, L)])) for L in levels if by[(name, L)]]
        xs, mean, sd = zip(*pts)
        ax.errorbar(xs, mean, yerr=sd, color=color, lw=2, marker="o", ms=5, capsize=3,
                    markeredgecolor="white", label=name)
    top = max(levels)
    ax.annotate("Redis și Nginx: aproape suprapuse (o întârziere per verificare)",
                (top * 0.75, st.mean(by[("Nginx", levels[-1])]) * 0.75), xytext=(top * 0.42, top * 1.35),
                fontsize=7.5, color=INK, arrowprops=dict(arrowstyle="-", color=MUTED, lw=0.8))
    ax.set_xlabel("latență injectată de Toxiproxy, pe sens (ms)")
    ax.set_ylabel("latență măsurată de monitor (ms)")
    ax.set_xlim(-10, max(levels) * 1.05)
    ax.legend(loc="upper left")
    save(fig, out, "latency.png")
    md.append("\n## E2 Latență măsurată vs injectată (ms, medie ± σ)\n\n| injectat | " +
              " | ".join(SERIES) + " |\n|---|" + "---|" * len(SERIES))
    for L in levels:
        cells = []
        for name in SERIES:
            m, s = ms(by[(name, L)]) if by[(name, L)] else (float("nan"), 0)
            cells.append(f"{m:.1f} ± {s:.1f}")
        md.append(f"| {L} | " + " | ".join(cells) + " |")
    base = {n: st.mean(by[(n, 0)]) for n in SERIES if by[(n, 0)]}
    md.append("\nPanta (ms măsurați în plus / ms injectat), regresie pe medii:")
    for name in SERIES:
        xs = [L for L in levels if by[(name, L)]]
        ys = [st.mean(by[(name, L)]) for L in xs]
        mx, my = st.mean(xs), st.mean(ys)
        slope = sum((x - mx) * (y - my) for x, y in zip(xs, ys)) / sum((x - mx) ** 2 for x in xs)
        md.append(f"- {name}: {slope:.2f} (bază la 0 ms: {base.get(name, float('nan')):.1f} ms)")


def runs_at_least(seq, k):
    """Alerts a threshold-k alerter would send for a sequence of up(1)/down(0)."""
    alerts, run = 0, 0
    for up in seq:
        run = 0 if up else run + 1
        if run == k:
            alerts += 1
    return alerts


def flaky(d, out, md):
    rows = read(os.path.join(d, "flaky.csv"))
    seqs = defaultdict(list)
    for r in rows:
        seqs[int(r["reset_percent"])].append(int(r["up"]))
    summary = {int(r["reset_percent"]): r for r in read(os.path.join(d, "flaky_summary.csv"))}
    levels = sorted(seqs)
    ks = [1, 2, 3, 4]
    colors = [BLUE, ORANGE, AQUA]
    fig, ax = plt.subplots(figsize=(6.5, 3.4))
    width = 0.8 / len(levels)
    for i, p in enumerate(levels):
        n = len(seqs[p])
        ys = [100 * runs_at_least(seqs[p], k) / n for k in ks]
        xs = [k + (i - (len(levels) - 1) / 2) * width for k in ks]
        ax.bar(xs, ys, width=width - 0.03, color=colors[i], label=f"{p}% conexiuni resetate")
        for x, y in zip(xs, ys):
            ax.text(x, y + 0.4, f"{y:.0f}", ha="center", fontsize=7, color=INK)
    ax.set_xticks(ks, [f"prag {k}" for k in ks])
    ax.set_ylabel("alerte DOWN false la 100 de verificări")
    ax.legend(loc="upper right")
    save(fig, out, "flaky.png")
    md.append("\n## E3 Alarme false sub resetări aleatoare (Redis)\n\n| resetări | verificări | eșuate | DOWN reale (prag 3) | prag 1 | prag 2 | prag 3 (sim.) | prag 4 |\n|---|---|---|---|---|---|---|---|")
    for p in levels:
        s, seq = summary[p], seqs[p]
        sims = " | ".join(str(runs_at_least(seq, k)) for k in ks)
        md.append(f"| {p}% | {s['checks']} | {s['failed']} | {s['down_alerts_threshold3']} | {sims} |")


def overhead(d, out, md):
    rows = read(os.path.join(d, "overhead.csv"))
    n = [int(r["targets"]) for r in rows]
    fig, axes = plt.subplots(1, 3, figsize=(8.5, 2.8))
    for ax, key, label in ((axes[0], "cpu_percent", "CPU (% dintr-un nucleu)"),
                           (axes[1], "rss_mb", "memorie RSS (MB)"),
                           (axes[2], "checks_per_s", "verificări / s realizate")):
        ys = [float(r[key]) for r in rows]
        ax.plot(n, ys, color=BLUE, lw=2, marker="o", ms=5, markeredgecolor="white")
        ax.set_title(label, fontsize=9, color=INK, loc="left")
        ax.set_xlabel("număr de ținte")
        for x, y in zip(n, ys):
            ax.annotate(f"{y:g}", (x, y), textcoords="offset points", xytext=(0, 6),
                        ha="center", fontsize=7, color=INK)
        ax.margins(y=0.2)
    axes[2].plot(n, n, color=MUTED, lw=1, ls="--")
    axes[2].text(n[-1], n[-1] * 0.82, "ideal (1/s per țintă)", color=MUTED, fontsize=7, ha="right")
    fig.tight_layout()
    save(fig, out, "overhead.png")
    md.append("\n## E4 Cost resurse (interval 1 s, ținte HTTP)\n\n| ținte | CPU % | RSS MB | verificări/s |\n|---|---|---|---|")
    for r in rows:
        md.append(f"| {r['targets']} | {r['cpu_percent']} | {r['rss_mb']} | {r['checks_per_s']} |")


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--dir", default=os.path.join(ROOT, "results"))
    args = ap.parse_args()
    out = os.path.join(args.dir, "plots")
    os.makedirs(out, exist_ok=True)
    md = ["# Rezumat experimente\n"]
    for name, fn in (("detection", detection), ("latency", latency),
                     ("flaky", flaky), ("overhead", overhead)):
        if os.path.exists(os.path.join(args.dir, f"{name}.csv")):
            fn(args.dir, out, md)
    with open(os.path.join(args.dir, "summary.md"), "w") as f:
        f.write("\n".join(md) + "\n")
    print("\n".join(md))


if __name__ == "__main__":
    main()
