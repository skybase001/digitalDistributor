#!/usr/bin/env bash
set -euo pipefail
umask 077

require() {
  local name
  for name in "$@"; do
    if [[ -z ${!name:-} ]]; then echo "Missing configuration: $name" >&2; exit 1; fi
  done
}
: "${DEPLOY_HOST:?Missing deployment host}"
require DEPLOY_USER DEPLOY_COMPOSE_FILE DEPLOY_SSH_PRIVATE_KEY DEPLOY_SSH_KNOWN_HOSTS \
  DD_API_IMAGE DD_XIANYU_IMAGE GHCR_TOKEN GHCR_USERNAME GITHUB_REPOSITORY
DEPLOY_PORT=${DEPLOY_PORT:-22}
BASTION_PORT=${BASTION_PORT:-22}
DEPLOY_XIANYU_ENABLED=${DEPLOY_XIANYU_ENABLED:-false}
DEPLOY_ENV_FILE=${DEPLOY_ENV_FILE:-${DEPLOY_COMPOSE_FILE%/*}/.env}
for file in "$DEPLOY_COMPOSE_FILE" "$DEPLOY_ENV_FILE"; do
  [[ $file =~ ^/[[:alnum:]_./-]+$ && $file != */../* ]] || exit 1
done
[[ $DEPLOY_XIANYU_ENABLED == true || $DEPLOY_XIANYU_ENABLED == false ]] || exit 1
repo="ghcr.io/${GITHUB_REPOSITORY,,}"
[[ $DD_API_IMAGE == "$repo@sha256:"* && $DD_XIANYU_IMAGE == "$repo-xianyu@sha256:"* ]] || exit 1
for image in "$DD_API_IMAGE" "$DD_XIANYU_IMAGE"; do
  [[ ${image#*@} =~ ^sha256:[a-f0-9]{64}$ ]] || exit 1
done

dir=$(mktemp -d)
trap 'rm -rf -- "$dir"' EXIT
cat > "$dir/config" <<EOF
Host *
  BatchMode yes
  StrictHostKeyChecking yes
  ForwardAgent no
  IdentitiesOnly yes
  ConnectTimeout 20
  ServerAliveInterval 15
  ServerAliveCountMax 3
EOF
write_host() {
  local alias=$1 host=$2 user=$3 port=$4
  [[ $host =~ ^[a-zA-Z0-9][a-zA-Z0-9.:-]*$ && $user =~ ^[a-zA-Z0-9_][a-zA-Z0-9_-]*$ ]] || exit 1
  [[ $port =~ ^[0-9]{1,5}$ ]] && ((10#$port > 0 && 10#$port <= 65535)) || exit 1
  printf '%s\n' "$5" | tr -d '\r' > "$dir/$alias.key"
  printf '%s\n' "$6" | tr -d '\r' > "$dir/$alias.hosts"
  cat >> "$dir/config" <<EOF
Host $alias
  HostName $host
  User $user
  Port $port
  IdentityFile $dir/$alias.key
  UserKnownHostsFile $dir/$alias.hosts
EOF
}
if [[ -n ${BASTION_HOST:-} ]]; then
  require BASTION_USER BASTION_SSH_PRIVATE_KEY BASTION_SSH_KNOWN_HOSTS
  write_host bastion "$BASTION_HOST" "$BASTION_USER" "$BASTION_PORT" "$BASTION_SSH_PRIVATE_KEY" "$BASTION_SSH_KNOWN_HOSTS"
fi
write_host deployment "$DEPLOY_HOST" "$DEPLOY_USER" "$DEPLOY_PORT" "$DEPLOY_SSH_PRIVATE_KEY" "$DEPLOY_SSH_KNOWN_HOSTS"
if [[ -n ${BASTION_HOST:-} ]]; then echo '  ProxyJump bastion' >> "$dir/config"; fi

# Only the encrypted SSH stdin stream carries the short-lived registry credential.
{
  printf 'GHCR_TOKEN=%q\nGHCR_USERNAME=%q\n' "$GHCR_TOKEN" "$GHCR_USERNAME"
  printf 'DD_API_IMAGE=%q\nDD_XIANYU_IMAGE=%q\n' "$DD_API_IMAGE" "$DD_XIANYU_IMAGE"
  printf 'DEPLOY_COMPOSE_FILE=%q\nDEPLOY_ENV_FILE=%q\nDEPLOY_XIANYU_ENABLED=%q\n' \
    "$DEPLOY_COMPOSE_FILE" "$DEPLOY_ENV_FILE" "$DEPLOY_XIANYU_ENABLED"
  cat deploy/scripts/deploy-remote.sh
} | ssh -F "$dir/config" deployment 'bash -se'
