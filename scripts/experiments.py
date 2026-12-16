#!/usr/bin/env python3
"""Experimente reproductibile pentru status-dashboard.

Pornește monitorul într-un director temporar (configurația proiectului nu este
atinsă), injectează defecte prin Toxiproxy și scrie rezultatele în CSV.

    scripts/experiments.py [all|detection|latency|flaky|overhead] [--reps N] [--out results]

Cerințe: testbed-ul pornit (docker compose up -d), Go, Python 3 (doar stdlib).
Graficele se fac separat cu scripts/plot_results.py.
"""
import argparse
import csv
import datetime
import json
import math
import os
import platform
import random
import shutil
import subprocess
import sys
import tempfile
import threading
import time
import urllib.error
import urllib.request
from http.server import BaseHTTPRequestHandler, HTTPServer

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
DASH = "http://127.0.0.1:8080"
TOXI = "http://127.0.0.1:8474"

TARGETS = """targets:
  - name: Redis
    type: redis
    address: 127.0.0.1:16379
    timeout: 2s
  - name: Nginx
    type: http
    address: http://127.0.0.1:18080/
    timeout: 2s
  - name: Postgres
    type: postgres
    address: postgres://postgres:test@127.0.0.1:15432/postgres?sslmode=disable
    timeout: 3s
"""


def log(msg):
    print(time.strftime("%H:%M:%S"), msg, flush=True)


# ---------- HTTP helpers ----------

def request(method, url, body=None, timeout=10):
    data = None if body is None else json.dumps(body).encode()
    req = urllib.request.Request(url, data=data, method=method)
    if data is not None:
        req.add_header("Content-Type", "application/json")
    with urllib.request.urlopen(req, timeout=timeout) as resp:
        raw = resp.read()
        return json.loads(raw) if raw else None


def toxi(method, path, body=None):
    return request(method, TOXI + path, body)


def toxi_reset():
    toxi("POST", "/reset")


def proxy_enabled(name, enabled):
    toxi("POST", f"/proxies/{name}", {"enabled": enabled})


def add_toxic(proxy, name, kind, attributes, toxicity=1.0):
    toxi("POST", f"/proxies/{proxy}/toxics", {
        "name": name, "type": kind, "stream": "downstream",
        "toxicity": toxicity, "attributes": attributes})


def status():
    return request("GET", DASH + "/api/status")


def set_interval(seconds):
    request("PUT", DASH + "/api/settings", {"interval": f"{seconds}s"})


# ---------- fake Discord webhook ----------

class Webhook:
    """Receives the alerts the monitor sends and timestamps them."""

    def __init__(self):
        self.events = []  # (time, content)
        self.lock = threading.Lock()
        outer = self

        class Handler(BaseHTTPRequestHandler):
            def do_POST(self):
                n = int(self.headers.get("Content-Length", 0))
                content = json.loads(self.rfile.read(n) or b"{}").get("content", "")
                with outer.lock:
                    outer.events.append((time.time(), content))
                self.send_response(204)
                self.end_headers()

            def log_message(self, *args):
                pass

        self.server = HTTPServer(("127.0.0.1", 0), Handler)
        self.url = f"http://127.0.0.1:{self.server.server_port}/hook"
        threading.Thread(target=self.server.serve_forever, daemon=True).start()

    def count(self):
        with self.lock:
            return len(self.events)

    def wait_for(self, start, needle, timeout):
        """Time of the first event after index start whose text contains needle."""
        deadline = time.time() + timeout
        while time.time() < deadline:
            with self.lock:
                for t, content in self.events[start:]:
                    if needle in content:
                        return t
            time.sleep(0.02)
        return None

    def matching(self, start, needle):
        with self.lock:
            return [t for t, c in self.events[start:] if needle in c]


# ---------- monitor process ----------

class Monitor:
    def __init__(self, out, webhook, targets=TARGETS):
        self.dir = tempfile.mkdtemp(prefix="sd-exp-")
        cfg = os.path.join(self.dir, "internal", "config")
        os.makedirs(cfg)
        with open(os.path.join(cfg, "objects.yaml"), "w") as f:
            f.write(targets)
        with open(os.path.join(cfg, "config.yaml"), "w") as f:
            f.write("interval: 2s\n")
        self.bin = os.path.join(self.dir, "status-dashboard")
        log("building monitor")
        subprocess.run(["go", "build", "-o", self.bin, "./cmd/server"], cwd=ROOT, check=True)
        env = dict(os.environ, DISCORD_WEBHOOK_URL=webhook.url)
        self.logfile = open(os.path.join(out, "monitor.log"), "w")
        self.proc = subprocess.Popen([self.bin], cwd=self.dir, env=env,
                                     stdout=self.logfile, stderr=subprocess.STDOUT)
        for _ in range(100):
            try:
                status()
                return
            except (urllib.error.URLError, ConnectionError):
                time.sleep(0.1)
        raise SystemExit("monitor did not start, see monitor.log")

    def usage(self):
        """(cpu seconds, rss KB) of the monitor process."""
        out = subprocess.run(["ps", "-o", "time=,rss=", "-p", str(self.proc.pid)],
                             capture_output=True, text=True).stdout.split()
        return parse_cputime(out[0]), int(out[1])

    def stop(self):
        self.proc.terminate()
        try:
            self.proc.wait(10)
        except subprocess.TimeoutExpired:
            self.proc.kill()
        self.logfile.close()
        shutil.rmtree(self.dir, ignore_errors=True)


def parse_cputime(s):
    # ps prints [[dd-]hh:]mm:ss[.cc]
    days = 0
    if "-" in s:
        d, s = s.split("-", 1)
        days = int(d)
    parts = [float(p) for p in s.split(":")]
    secs = 0.0
    for p in parts:
        secs = secs * 60 + p
    return days * 86400 + secs


def checked_at(c):
    return datetime.datetime.fromisoformat(c["checked"].replace("Z", "+00:00")).timestamp()


def collect(names, per_target, since, timeout):
    """Polls /api/status and returns {name: [check, ...]} with checks made after since."""
    seen = {n: {} for n in names}
    deadline = time.time() + timeout
    while time.time() < deadline:
        for t in status()["targets"]:
            if t["name"] in seen:
                for c in t["history"]:
                    if checked_at(c) >= since:
                        seen[t["name"]][(c["checked"], c["latencyMs"], c["up"])] = c
        if all(len(v) >= per_target for v in seen.values()):
            break
        time.sleep(0.3)
    return {n: [v[k] for k in sorted(v)][:per_target] for n, v in seen.items()}


def write_csv(path, header, rows):
    with open(path, "w", newline="") as f:
        w = csv.writer(f)
        w.writerow(header)
        w.writerows(rows)
    log(f"wrote {os.path.relpath(path, ROOT)} ({len(rows)} rows)")


# ---------- experiments ----------

def exp_detection(out, webhook, reps):
    """E1: time from failure to DOWN alert, and from repair to RECOVERED alert."""
    rows = []
    for interval in (1, 2, 5):
        log(f"E1 detection: interval {interval}s, {reps} runs")
        set_interval(interval)
        toxi_reset()
        time.sleep(2 * interval + 1)
        for rep in range(1, reps + 1):
            # fail at a random moment relative to the check schedule
            time.sleep(random.uniform(0, interval))
            start = webhook.count()
            t0 = time.time()
            proxy_enabled("redis", False)
            t_down = webhook.wait_for(start, "Redis** a picat", 10 * interval + 15)
            time.sleep(random.uniform(0, interval))  # repair at a random moment too
            start = webhook.count()
            t1 = time.time()
            proxy_enabled("redis", True)
            t_up = webhook.wait_for(start, "Redis** si-a revenit", 5 * interval + 15)
            if t_down is None or t_up is None:
                log(f"  run {rep}: missing alert, skipped")
                continue
            rows.append([interval, 3, rep, round(t_down - t0, 3), round(t_up - t1, 3)])
            log(f"  run {rep}: detect {t_down - t0:.2f}s, recover {t_up - t1:.2f}s")
            time.sleep(interval)
    write_csv(os.path.join(out, "detection.csv"),
              ["interval_s", "threshold", "run", "detect_s", "recover_s"], rows)


def exp_latency(out, samples):
    """E2: measured latency vs latency injected by Toxiproxy, per protocol."""
    rows = []
    set_interval(1)
    names = ["Redis", "Nginx", "Postgres"]
    for injected in (0, 50, 100, 200, 400):
        log(f"E2 latency: injecting {injected} ms")
        toxi_reset()
        if injected:
            for proxy in ("redis", "nginx", "postgres"):
                add_toxic(proxy, "lat", "latency", {"latency": injected, "jitter": 0})
        time.sleep(2.5)
        got = collect(names, samples, math.ceil(time.time()), samples * 1.5 + 30)
        for name, checks in got.items():
            for c in checks:
                rows.append([name, injected, c["checked"], int(c["up"]), c["latencyMs"]])
    toxi_reset()
    write_csv(os.path.join(out, "latency.csv"),
              ["target", "injected_ms", "checked", "up", "measured_ms"], rows)


def exp_flaky(out, webhook, checks):
    """E3: alerts caused by random connection resets (false alarms)."""
    rows, summary = [], []
    set_interval(1)
    for percent in (10, 30, 50):
        log(f"E3 flaky: {percent}% of connections reset, {checks} checks")
        toxi_reset()
        time.sleep(3)
        start = webhook.count()
        add_toxic("redis", "flaky", "reset_peer", {"timeout": 0}, toxicity=percent / 100)
        since = math.ceil(time.time())
        got = collect(["Redis"], checks, since, checks * 1.5 + 30)["Redis"]
        toxi_reset()
        downs = len(webhook.matching(start, "Redis** a picat"))
        fails = sum(1 for c in got if not c["up"])
        for i, c in enumerate(got, 1):
            rows.append([percent, i, int(c["up"])])
        summary.append([percent, len(got), fails, downs])
        log(f"  {fails}/{len(got)} checks failed, {downs} DOWN alerts sent")
        time.sleep(4)  # let the RECOVERED alert go out before the next level
    write_csv(os.path.join(out, "flaky.csv"), ["reset_percent", "check", "up"], rows)
    write_csv(os.path.join(out, "flaky_summary.csv"),
              ["reset_percent", "checks", "failed", "down_alerts_threshold3"], summary)


def exp_overhead(out, mon, window):
    """E4: CPU and memory of the monitor as the number of targets grows."""
    rows = []
    set_interval(1)
    toxi_reset()
    added = 0
    for total in (3, 50, 200, 500):
        while 3 + added < total:
            added += 1
            request("POST", DASH + "/api/targets", {
                "name": f"load-{added}", "type": "http",
                "address": "http://127.0.0.1:18080/", "timeout": "2s"})
        log(f"E4 overhead: {total} targets, measuring {window}s")
        time.sleep(3)
        since = math.ceil(time.time())
        cpu0, _ = mon.usage()
        t0 = time.time()
        time.sleep(window)
        cpu1, rss = mon.usage()
        elapsed = time.time() - t0
        st = status()["targets"]
        done = sum(1 for t in st for c in t["history"] if checked_at(c) >= since)
        rows.append([total, round(elapsed, 1), round(100 * (cpu1 - cpu0) / elapsed, 2),
                     round(rss / 1024, 1), done, round(done / elapsed, 1)])
        log(f"  cpu {100 * (cpu1 - cpu0) / elapsed:.1f}%, rss {rss / 1024:.1f} MB, {done / elapsed:.0f} checks/s")
    for i in range(1, added + 1):
        request("DELETE", f"{DASH}/api/targets/load-{i}")
    write_csv(os.path.join(out, "overhead.csv"),
              ["targets", "window_s", "cpu_percent", "rss_mb", "checks_done", "checks_per_s"], rows)


def main():
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("which", nargs="?", default="all",
                    choices=["all", "detection", "latency", "flaky", "overhead"])
    ap.add_argument("--reps", type=int, default=10, help="runs per setting in E1 (default 10)")
    ap.add_argument("--samples", type=int, default=20, help="checks per level in E2 (default 20)")
    ap.add_argument("--checks", type=int, default=100, help="checks per level in E3 (default 100)")
    ap.add_argument("--window", type=int, default=20, help="seconds measured per level in E4")
    ap.add_argument("--out", default=os.path.join(ROOT, "results"))
    args = ap.parse_args()

    try:
        toxi("GET", "/version")
    except (urllib.error.URLError, ConnectionError):
        sys.exit("Toxiproxy is not reachable on :8474 - run: docker compose up -d")
    try:
        status()
        sys.exit("something already listens on :8080 - stop the running dashboard first")
    except (urllib.error.URLError, ConnectionError):
        pass

    os.makedirs(args.out, exist_ok=True)
    with open(os.path.join(args.out, "environment.txt"), "w") as f:
        go = subprocess.run(["go", "version"], capture_output=True, text=True).stdout.strip()
        f.write(f"date: {time.strftime('%Y-%m-%d %H:%M:%S')}\n{go}\n"
                f"os: {platform.system()} {platform.release()} {platform.machine()}\n"
                f"args: {' '.join(sys.argv[1:])}\n")

    webhook = Webhook()
    mon = Monitor(args.out, webhook)
    try:
        if args.which in ("all", "detection"):
            exp_detection(args.out, webhook, args.reps)
        if args.which in ("all", "latency"):
            exp_latency(args.out, args.samples)
        if args.which in ("all", "flaky"):
            exp_flaky(args.out, webhook, args.checks)
        if args.which in ("all", "overhead"):
            exp_overhead(args.out, mon, args.window)
    finally:
        toxi_reset()
        mon.stop()
    log("done")


if __name__ == "__main__":
    main()
