#!/usr/bin/env bash
set -euo pipefail
umask 077
test -f "$DEPLOY_COMPOSE_FILE" && test -f "$DEPLOY_ENV_FILE" || {
  echo "Prepare the production Compose and env files first." >&2
  exit 1
}
export DD_API_IMAGE DD_XIANYU_IMAGE
DOCKER_CONFIG=$(mktemp -d)
export DOCKER_CONFIG
trap 'rm -rf -- "$DOCKER_CONFIG"' EXIT
compose=(docker compose --env-file "$DEPLOY_ENV_FILE" -f "$DEPLOY_COMPOSE_FILE")
apps=(api)
ports=(3000)
if [[ "$DEPLOY_XIANYU_ENABLED" == true ]]; then
  compose+=(--profile xianyu)
  apps+=(xianyu)
  ports+=(3001)
fi
"${compose[@]}" config --quiet
images=$("${compose[@]}" config --images)
grep -Fxq "$DD_API_IMAGE" <<< "$images" || { echo 'Compose is missing DD_API_IMAGE' >&2; exit 1; }
if [[ "$DEPLOY_XIANYU_ENABLED" == true ]]; then
  grep -Fxq "$DD_XIANYU_IMAGE" <<< "$images" || { echo 'Compose is missing DD_XIANYU_IMAGE' >&2; exit 1; }
fi
printf '%s' "$GHCR_TOKEN" | docker login ghcr.io -u "$GHCR_USERNAME" --password-stdin
unset GHCR_TOKEN
"${compose[@]}" pull "${apps[@]}"
"${compose[@]}" up -d --no-build --no-deps --wait --wait-timeout 120 "${apps[@]}"
"${compose[@]}" ps "${apps[@]}"
