#!/usr/bin/env python3
"""Compară latența raportată de monitor cu instrumentele standard.

    scripts/compare_tools.py [--samples 20] [--out results]

Măsoară prin aceleași porturi Toxiproxy, fără și cu 100 ms latență injectată:
  HTTP      monitor vs  curl -w %{time_total}
  Postgres  monitor vs  pg_isready  și  psql -c 'select 1'
  ICMP      monitor vs  ping -c N 8.8.8.8
Scrie results/compare.csv. Necesită curl, ping și (opțional) clientul PostgreSQL.
"""
import argparse
import csv
import os
import re
import shutil
import statistics
import subprocess
import time

import experiments as ex

TARGETS = """targets:
  - name: Nginx
    type: http
    address: http://127.0.0.1:18080/
    timeout: 2s
  - name: Postgres
    type: postgres
    address: postgres://postgres:test@127.0.0.1:15432/postgres?sslmode=disable
    timeout: 3s
  - name: Google DNS
    type: ping
    address: 8.8.8.8
    timeout: 3s
"""
PG_ENV = dict(os.environ, PGPASSWORD="test", PGCONNECT_TIMEOUT="3")


def timed(cmd, env=None):
    t = time.perf_counter()
    r = subprocess.run(cmd, capture_output=True, text=True, env=env)
    return (time.perf_counter() - t) * 1000, r


def tool_samples(name, n):
    out = []
    for _ in range(n):
        if name == "curl":
            r = subprocess.run(["curl", "-s", "-o", "/dev/null", "-w", "%{time_total}",
                                "http://127.0.0.1:18080/"], capture_output=True, text=True)
            out.append(float(r.stdout) * 1000)
        elif name == "pg_isready":
            ms, r = timed(["pg_isready", "-h", "127.0.0.1", "-p", "15432", "-q"])
            if r.returncode == 0:
                out.append(ms)
        elif name == "psql":
            ms, r = timed(["psql", "-h", "127.0.0.1", "-p", "15432", "-U", "postgres", "-d", "postgres",
                           "-tAc", "select 1"], env=PG_ENV)
            if r.returncode == 0:
                out.append(ms)
        time.sleep(0.2)
    return out


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--samples", type=int, default=20)
    ap.add_argument("--out", default=os.path.join(ex.ROOT, "results"))
    args = ap.parse_args()
    os.makedirs(args.out, exist_ok=True)
    webhook = ex.Webhook()
    mon = ex.Monitor(args.out, webhook, TARGETS)
    rows = []
    try:
        ex.set_interval(1)
        for injected in (0, 100):
            ex.log(f"compare: {injected} ms injected")
            ex.toxi_reset()
            if injected:
                for proxy in ("nginx", "postgres"):
                    ex.add_toxic(proxy, "lat", "latency", {"latency": injected, "jitter": 0})
            time.sleep(2.5)
            since = time.time()
            tools = {"curl": tool_samples("curl", args.samples)}
            for t in ("pg_isready", "psql"):
                if shutil.which(t):
                    tools[t] = tool_samples(t, args.samples)
            got = ex.collect(["Nginx", "Postgres"], args.samples, since, args.samples * 2 + 30)
            mon_ms = {n: [c["latencyMs"] for c in cs if c["up"]] for n, cs in got.items()}
            for tool, target in (("curl", "Nginx"), ("pg_isready", "Postgres"), ("psql", "Postgres")):
                if tool in tools and tools[tool]:
                    rows.append([target, tool, injected, round(statistics.mean(tools[tool]), 2),
                                 round(statistics.mean(mon_ms[target]), 2), len(tools[tool])])
        ex.toxi_reset()
        ex.log("compare: ping 8.8.8.8")
        since = time.time()
        r = subprocess.run(["ping", "-c", str(args.samples), "-i", "1", "8.8.8.8"], capture_output=True, text=True)
        m = re.search(r"= [\d.]+/([\d.]+)/", r.stdout)
        got = ex.collect(["Google DNS"], args.samples, since, args.samples * 2 + 30)["Google DNS"]
        mon_ping = [c["latencyMs"] for c in got if c["up"]]
        if m and mon_ping:
            rows.append(["Google DNS", "ping", 0, float(m.group(1)), round(statistics.mean(mon_ping), 2), args.samples])
    finally:
        ex.toxi_reset()
        mon.stop()
    ex.write_csv(os.path.join(args.out, "compare.csv"),
                 ["target", "tool", "injected_ms", "tool_ms", "monitor_ms", "samples"], rows)


if __name__ == "__main__":
    main()
