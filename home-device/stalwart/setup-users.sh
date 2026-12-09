#!/bin/bash
# Add a mail account to Stalwart 1.x
#
# Stalwart 1.x keeps accounts in its data store, managed with stalwart-cli
# (bundled in DarkPipe's Stalwart image) or the web admin at
# http://<home-device>:8081. This script runs stalwart-cli inside the running
# stalwart container to add one account, or to reset its password if the
# account already exists.
#
# Usage (from the home-device directory, with the stalwart profile running):
#   ./stalwart/setup-users.sh alice@example.com          # regular user
#   ./stalwart/setup-users.sh bob@example.com Admin      # administrator
#
# The new account's password is asked for at the prompt. The script signs in
# as ADMIN_EMAIL with ADMIN_PASSWORD, read from the environment or asked for.
# A domain that Stalwart does not know yet is added first.
#
# Aliases, quotas and catch-all addresses are set in the web admin.

set -euo pipefail

CONTAINER="${STALWART_CONTAINER:-stalwart}"

usage() {
  echo "Usage: $0 user@domain [User|Admin]" >&2
  exit 1
}

[[ $# -ge 1 && $# -le 2 ]] || usage
email="$1"
role="${2:-User}"
[[ "$role" == "User" || "$role" == "Admin" ]] || usage

name="${email%@*}"
domain="${email#*@}"
if [[ -z "$name" || "$domain" == "$email" || -z "$domain" ]]; then
  echo "ERROR: '${email}' is not an email address" >&2
  exit 1
fi

json_escape() {
  if [[ "$1" =~ [[:cntrl:]] ]]; then
    echo "ERROR: value contains a control character" >&2
    exit 1
  fi
  local v="${1//\\/\\\\}"
  printf '%s' "${v//\"/\\\"}"
}

if [[ -z "${ADMIN_EMAIL:-}" ]]; then
  read -r -p "Admin email (ADMIN_EMAIL): " ADMIN_EMAIL
fi
if [[ -z "${ADMIN_PASSWORD:-}" ]]; then
  read -r -s -p "Admin password for ${ADMIN_EMAIL}: " ADMIN_PASSWORD
  echo
fi

read -r -s -p "New password for ${email}: " password
echo
read -r -s -p "Repeat the password: " password2
echo
if [[ -z "$password" || "$password" != "$password2" ]]; then
  echo "ERROR: the passwords are empty or do not match" >&2
  exit 1
fi

plan="$(printf '%s\n%s\n' \
  "{\"@type\":\"upsert\",\"object\":\"Domain\",\"matchOn\":[\"name\"],\"value\":{\"dom\":{\"name\":\"$(json_escape "$domain")\"}}}" \
  "{\"@type\":\"upsert\",\"object\":\"Account\",\"matchOn\":[\"name\",\"domainId\"],\"value\":{\"acct\":{\"@type\":\"User\",\"name\":\"$(json_escape "$name")\",\"domainId\":\"#dom\",\"roles\":{\"@type\":\"${role}\"},\"credentials\":{\"0\":{\"@type\":\"Password\",\"secret\":\"$(json_escape "$password")\"}}}}}")"

# The plan holds the new password, so it goes over stdin into a private file
# on the container's /tmp (a tmpfs) and is removed right after it is applied.
# The admin password reaches the CLI through the environment, never argv.
export STALWART_USER="$ADMIN_EMAIL" STALWART_PASSWORD="$ADMIN_PASSWORD"
printf '%s\n' "$plan" | docker exec -i \
  -e STALWART_USER -e STALWART_PASSWORD \
  -e STALWART_URL=http://127.0.0.1:8080 -e STALWART_AUTH=basic \
  -e HOME=/tmp/darkpipe-cli \
  "$CONTAINER" sh -c '
    set -e
    umask 077
    mkdir -p /tmp/darkpipe-cli
    plan=$(mktemp /tmp/darkpipe-cli/plan.XXXXXX)
    trap "rm -f \"$plan\"" EXIT
    cat > "$plan"
    stalwart-cli apply --file "$plan"
  '

echo "Account ${email} is ready (role: ${role})."
