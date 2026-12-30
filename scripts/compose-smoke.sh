#!/usr/bin/env bash
# Smoke test for docker compose: a flag toggled through replica 1 must reach
# an SSE stream connected to replica 2 (Postgres LISTEN/NOTIFY fan-out), and a
# scheduled change must be applied once although both replicas watch the clock.
set -euo pipefail
TOKEN=${TOKEN:-dev-admin-token-change-me}
A=http://localhost:8080
B=http://localhost:8081

cleanup() { [[ -n "${CURL_PID:-}" ]] && kill "$CURL_PID" 2>/dev/null || true; }
trap cleanup EXIT

docker compose up -d --wait postgres
docker compose up -d server1 server2
for url in $A $B; do
  for i in $(seq 1 60); do
    curl -fsS "$url/readyz" >/dev/null 2>&1 && break
    sleep 1
    [[ $i == 60 ]] && { echo "$url never became ready"; docker compose logs; exit 1; }
  done
done

# The image serves the dashboard too.
curl -fsS "$A/" | grep -q '<div id="root">' || { echo "dashboard not served"; exit 1; }

auth=(-H "Authorization: Bearer $TOKEN" -H "Content-Type: application/json")
key=$(curl -fsS "${auth[@]}" -X POST "$A/api/v1/environments/development/keys" -d '{"name":"smoke"}' | python3 -c 'import json,sys; print(json.load(sys.stdin)["secret"])')
flag="smoke-$(date +%s)"
curl -fsS "${auth[@]}" -X POST "$A/api/v1/flags" -d "{\"key\":\"$flag\"}" >/dev/null

out=$(mktemp)
curl -sN -H "Authorization: Bearer $key" "$B/sdk/v1/stream" >"$out" &
CURL_PID=$!
sleep 1
curl -fsS "${auth[@]}" -X POST "$A/api/v1/flags/$flag/environments/development/toggle" -d '{"enabled":true}' >/dev/null

wait_for() { # pattern, what
  for _ in $(seq 1 100); do
    grep -q "$1" "$out" && { echo "OK: $2"; return; }
    sleep 0.1
  done
  echo "FAIL: $2"; cat "$out"; exit 1
}
wait_for "\"key\":\"$flag\".*\"enabled\":true" "toggle on server1 reached an SSE client on server2"

run_at=$(python3 -c 'import datetime as d; print((d.datetime.now(d.timezone.utc) + d.timedelta(seconds=2)).isoformat())')
curl -fsS "${auth[@]}" -X POST "$A/api/v1/flags/$flag/environments/development/schedule" -d "{\"runAt\":\"$run_at\",\"fallthrough\":{\"variation\":1}}" >/dev/null
wait_for "\"key\":\"$flag\".*\"fallthrough\":{\"variation\":1}" "scheduled change reached an SSE client on server2"
sleep 2 # time for the other replica to look at it too
applied=$(curl -fsS "${auth[@]}" "$B/api/v1/audit?resourceKey=$flag" | grep -o '"flag.scheduled_change"' | wc -l)
[[ $applied == 1 ]] || { echo "FAIL: scheduled change applied $applied times"; exit 1; }
echo "OK: applied exactly once"
