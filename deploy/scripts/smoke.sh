#!/usr/bin/env bash
set -euo pipefail

container=$(docker run --detach --pull=never --publish 127.0.0.1::3000 \
  -e API_KEY=ci-only-000000000000000000000000000000 \
  -e PURCHASE_ENABLED=false dd-server:ci)
trap 'docker rm -f "$container" >/dev/null' EXIT
address=$(docker port "$container" 3000/tcp)
curl -fsS --retry 15 --retry-all-errors --retry-delay 2 --max-time 4 "http://$address/health/live"
[[ $(curl -sS -o /dev/null -w '%{http_code}' "http://$address/api/v1/orders") == 401 ]]
