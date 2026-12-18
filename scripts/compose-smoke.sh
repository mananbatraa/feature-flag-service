#!/usr/bin/env bash
# Smoke test for docker compose: a flag toggled through replica 1 must reach
# an SSE stream connected to replica 2 (Postgres LISTEN/NOTIFY fan-out).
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

for i in $(seq 1 50); do
  if grep -q "\"key\":\"$flag\".*\"enabled\":true" "$out"; then
    echo "OK: toggle on server1 reached an SSE client on server2"
    exit 0
  fi
  sleep 0.1
done
echo "FAIL: patch never arrived on server2"; cat "$out"; exit 1
