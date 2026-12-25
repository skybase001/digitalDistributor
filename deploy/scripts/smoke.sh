#!/usr/bin/env bash
set -euo pipefail
export DD_API_IMAGE=dd-server:ci DD_XIANYU_IMAGE=dd-xianyu:ci
export POSTGRES_PASSWORD=ci-only API_KEY=ci-only-000000000000000000000000000000
export XY_ACCOUNT=ci XY_SHOP=ci CORE_TOKEN="$API_KEY"
export XY_TOKEN=bridge-test-0000000000000000000000000000
export XY_ITEMS_JSON='{"test":{"product_id":"prod_1","max_unit_price":"1"}}'
export XY_DATABASE_URL="postgres://distributor:$POSTGRES_PASSWORD@postgres:5432/distributor?sslmode=disable"
export PURCHASE_ENABLED=false G2BULK_API_KEY='' G2BULK_PUBLIC_CATALOG=false
compose=(docker compose --env-file /dev/null -p "dd-smoke-$$" -f deploy/compose.yaml --profile xianyu)
cleanup() {
  "${compose[@]}" down --volumes
}
"${compose[@]}" config --quiet
trap cleanup EXIT
"${compose[@]}" up -d --no-build --wait --wait-timeout 120
for port in 3000 3001; do
  curl -fsS --retry 15 --retry-all-errors --retry-delay 2 --max-time 4 "http://127.0.0.1:$port/health/ready"
done
[[ $(curl -sS -o /dev/null -w '%{http_code}' http://127.0.0.1:3000/api/v1/orders) == 401 ]]
