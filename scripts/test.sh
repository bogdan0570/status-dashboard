#!/usr/bin/env bash
# Run the project's tests.
#
# Usage: scripts/test.sh [unit|integration|all|cover]
#   unit         go vet + unit tests with the race detector (default, no Docker needed)
#   integration  starts the docker-compose testbed if needed, then runs the
#                integration tests against the real services through Toxiproxy
#   all          unit, then integration
#   cover        unit tests with a coverage report (coverage/coverage.html)

set -euo pipefail
cd "$(dirname "$0")/.."

TOXI_API="${TOXIPROXY_API:-http://localhost:8474}"

step() { printf '\n==> %s\n' "$*"; }

unit() {
	step "go vet"
	go vet ./...
	step "unit tests (race detector on)"
	go test -race -count=1 ./...
}

wait_for() { # wait_for <description> <command...>
	local what=$1; shift
	for _ in $(seq 1 30); do
		if "$@" >/dev/null 2>&1; then return 0; fi
		sleep 1
	done
	echo "error: $what not ready after 30s" >&2
	exit 1
}

testbed() {
	command -v docker >/dev/null || { echo "error: docker is not installed" >&2; exit 1; }
	if ! curl -sf -m 2 "$TOXI_API/version" >/dev/null; then
		step "starting the testbed (docker compose up -d)"
		docker compose up -d
	fi
	wait_for "Toxiproxy" curl -sf -m 2 "$TOXI_API/version"
	curl -sf -m 5 -X POST "$TOXI_API/reset" >/dev/null # start from a healthy state
	wait_for "Postgres" docker compose exec -T postgres pg_isready -U postgres
	wait_for "Redis" docker compose exec -T redis redis-cli ping
}

integration() {
	testbed
	step "integration tests (race detector on)"
	# grep hides the per-check log lines; pipefail keeps go test's exit code
	go test -race -count=1 -tags integration -run Integration -v ./cmd/server/ |
		grep -E '^(=== RUN|--- |    |ok|FAIL|PASS|panic)'
}

cover() {
	mkdir -p coverage
	step "unit tests with coverage"
	go test -count=1 -coverprofile=coverage/coverage.out ./...
	go tool cover -func=coverage/coverage.out | tail -1
	go tool cover -html=coverage/coverage.out -o coverage/coverage.html
	echo "report: coverage/coverage.html"
}

case "${1:-unit}" in
unit) unit ;;
integration) integration ;;
all) unit; integration ;;
cover) cover ;;
-h | --help | help) sed -n '2,10p' "$0" ;;
*) echo "unknown mode '$1' (use unit, integration, all or cover)" >&2; exit 1 ;;
esac

step "all good"
