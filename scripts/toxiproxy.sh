#!/usr/bin/env bash
# Control the Toxiproxy proxies from docker-compose.yml to simulate network
# problems in front of the monitored services. Talks to the Toxiproxy HTTP API
# with curl, so toxiproxy-cli does not need to be installed.
#
# Usage: scripts/toxiproxy.sh <command> [args]   (run with no args for help)

set -euo pipefail

API="${TOXIPROXY_API:-http://localhost:8474}"
PROXIES="orarapp nginx redis postgres"

usage() {
	cat <<EOF
Usage: $0 <command> [args]

Proxies: $PROXIES

  status                          show every proxy and its toxics
  down     <proxy>                disable the proxy: connections are refused
  up       <proxy>                enable the proxy again
  latency  <proxy> <ms> [jitter]  add delay to every response (jitter in ms, optional)
  timeout  <proxy> [ms]           stop passing data; close after ms (0 = hang forever, default)
  reset    <proxy>                reset every connection immediately (TCP RST)
  flaky    <proxy> <percent>      reset that percent of connections, the rest work
  bandwidth <proxy> <KB/s>        limit the response bandwidth
  clear    <proxy>                remove all toxics from the proxy (keeps up/down state)
  heal                            enable every proxy and remove every toxic

Examples:
  $0 down redis          # Redis looks DOWN to the monitor
  $0 latency postgres 300 50
  $0 flaky nginx 30
  $0 heal
EOF
}

die() { echo "error: $*" >&2; exit 1; }

check_api() {
	curl -sf -m 3 "$API/version" >/dev/null ||
		die "Toxiproxy API not reachable at $API (run: docker compose up -d)"
}

check_proxy() {
	[[ -n "${1:-}" ]] || die "missing proxy name ($PROXIES)"
	[[ " $PROXIES " == *" $1 "* ]] || die "unknown proxy '$1' (use one of: $PROXIES)"
}

check_number() {
	[[ "${2:-}" =~ ^[0-9]+$ ]] || die "$1 must be a whole number, got '${2:-}'"
}

# api METHOD PATH [JSON]: call the API and fail with its error message.
api() {
	local method=$1 path=$2 body=${3:-}
	local out code
	if [[ -n "$body" ]]; then
		out=$(curl -s -m 5 -w '\n%{http_code}' -X "$method" "$API$path" -H 'Content-Type: application/json' -d "$body")
	else
		out=$(curl -s -m 5 -w '\n%{http_code}' -X "$method" "$API$path")
	fi
	code=${out##*$'\n'}
	[[ "$code" =~ ^2 ]] || die "$method $path -> HTTP $code: ${out%$'\n'*}"
}

# set_toxic PROXY NAME TYPE TOXICITY ATTRIBUTES_JSON: (re)create one toxic.
set_toxic() {
	local proxy=$1 name=$2 type=$3 toxicity=$4 attrs=$5
	curl -s -m 5 -o /dev/null -X DELETE "$API/proxies/$proxy/toxics/$name" || true
	api POST "/proxies/$proxy/toxics" \
		"{\"name\":\"$name\",\"type\":\"$type\",\"stream\":\"downstream\",\"toxicity\":$toxicity,\"attributes\":$attrs}"
}

status() {
	local json
	json=$(curl -sf -m 5 "$API/proxies") || die "could not read proxies"
	if command -v python3 >/dev/null; then
		python3 -I -c '
import json, sys
for name, p in sorted(json.load(sys.stdin).items()):
    state = "UP  " if p["enabled"] else "DOWN"
    toxics = ", ".join(
        "%s(%s)" % (t["type"], ",".join("%s=%s" % kv for kv in t["attributes"].items()))
        + ("" if t.get("toxicity", 1) == 1 else " %d%%" % round(t["toxicity"] * 100))
        for t in p["toxics"]) or "-"
    print("%-9s %s  %-14s -> %-28s toxics: %s" % (name, state, p["listen"], p["upstream"], toxics))
' <<<"$json"
	else
		echo "$json"
	fi
}

cmd=${1:-}
[[ -n "$cmd" ]] || { usage; exit 1; }
shift
check_api

case "$cmd" in
status)
	status ;;
down)
	check_proxy "${1:-}"
	api POST "/proxies/$1" '{"enabled":false}'
	echo "$1: DOWN (connections refused)" ;;
up)
	check_proxy "${1:-}"
	api POST "/proxies/$1" '{"enabled":true}'
	echo "$1: UP" ;;
latency)
	check_proxy "${1:-}"; check_number latency "${2:-}"
	jitter=${3:-0}; check_number jitter "$jitter"
	set_toxic "$1" latency latency 1 "{\"latency\":$2,\"jitter\":$jitter}"
	echo "$1: +${2}ms latency (jitter ${jitter}ms)" ;;
timeout)
	check_proxy "${1:-}"
	ms=${2:-0}; check_number timeout "$ms"
	set_toxic "$1" timeout timeout 1 "{\"timeout\":$ms}"
	if [[ "$ms" == 0 ]]; then echo "$1: connections hang (no data passes)"; else echo "$1: no data, connections closed after ${ms}ms"; fi ;;
reset)
	check_proxy "${1:-}"
	set_toxic "$1" reset reset_peer 1 '{"timeout":0}'
	echo "$1: every connection is reset" ;;
flaky)
	check_proxy "${1:-}"; check_number percent "${2:-}"
	(( $2 <= 100 )) || die "percent must be 0-100"
	toxicity=$(awk "BEGIN { printf \"%.2f\", $2 / 100 }")
	set_toxic "$1" flaky reset_peer "$toxicity" '{"timeout":0}'
	echo "$1: ${2}% of connections are reset" ;;
bandwidth)
	check_proxy "${1:-}"; check_number bandwidth "${2:-}"
	set_toxic "$1" bandwidth bandwidth 1 "{\"rate\":$2}"
	echo "$1: limited to ${2} KB/s" ;;
clear)
	check_proxy "${1:-}"
	for t in latency timeout reset flaky bandwidth; do
		curl -s -m 5 -o /dev/null -X DELETE "$API/proxies/$1/toxics/$t" || true
	done
	echo "$1: toxics removed" ;;
heal)
	api POST "/reset"
	echo "all proxies UP, all toxics removed" ;;
-h | --help | help)
	usage ;;
*)
	usage; exit 1 ;;
esac
