#!/usr/bin/env bash
# Live-demo scenario: breaks the services one after another through Toxiproxy
# so the dashboard and the Discord alerts react, then heals everything.
#
# Usage: scripts/demo.sh [seconds per step]   (default 30)
# Tip: set the check interval to 5s in the dashboard first, so each step
# reaches the 3-failure alert threshold (3 x 5s = 15s) well inside a step.

set -euo pipefail

STEP=${1:-30}
TOXI="$(dirname "$0")/toxiproxy.sh"

pause() {
	echo "   ...waiting ${STEP}s (watch the dashboard)"
	sleep "$STEP"
}

trap 'echo; echo "interrupted: healing everything"; "$TOXI" heal' INT TERM

"$TOXI" heal
echo
echo "1) Redis goes DOWN (proxy disabled -> connection refused)"
"$TOXI" down redis
pause
echo "   Redis comes back -> RECOVERED alert"
"$TOXI" up redis
pause

echo "2) Postgres gets slow (+400ms) -> Slow badge; Slow alert if it has maxLatency"
"$TOXI" latency postgres 400 50
pause
echo "   Latency removed -> latency OK"
"$TOXI" clear postgres
pause

echo "3) Nginx hangs (no data passes) -> DOWN by timeout, other targets unaffected"
"$TOXI" timeout nginx
pause
"$TOXI" clear nginx

echo "4) Nginx is flaky (50% of connections reset) -> alert threshold filters single failures"
"$TOXI" flaky nginx 50
pause

"$TOXI" heal
echo
echo "Demo finished, everything healed."
"$TOXI" status
