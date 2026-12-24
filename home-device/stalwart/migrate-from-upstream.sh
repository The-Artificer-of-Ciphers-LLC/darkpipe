#!/bin/bash
# Move mail from a plain upstream Stalwart 1.x container into DarkPipe's
# Stalwart image.
#
# Who needs this: anyone who ran the stalwart profile from DarkPipe v1.1.3 to
# v1.2.1. Those releases started stalwartlabs/stalwart:latest (Stalwart 1.x),
# which ignored DarkPipe's config.toml and kept its settings and mail in
# anonymous Docker volumes at /etc/stalwart and /var/lib/stalwart, not in the
# mail-data volume. DarkPipe's current image keeps them in mail-data, so the
# old data has to be copied across once.
#
# It uses Stalwart's own offline dump (stalwart --export / --import), so it
# does not depend on which store the old server used. Run it from the
# home-device directory:
#
#   1. Before you upgrade, with the old stalwart container still there:
#        ./stalwart/migrate-from-upstream.sh export ~/stalwart-migration
#      This stops the container, saves a raw backup of both of its volumes
#      (volumes.tar.gz) and writes the dump (dump/).
#   2. Upgrade DarkPipe, but do not start the stalwart service yet, then:
#        ./stalwart/migrate-from-upstream.sh import ~/stalwart-migration
#      This loads the dump into the empty mail-data volume.
#   3. Start the stack (docker compose --profile stalwart up -d), then:
#        ./stalwart/migrate-from-upstream.sh reindex
#      This asks Stalwart to rebuild its search index, which the dump leaves
#      out.
#
# Nothing here deletes the old volumes or the backup. Remove them yourself
# once mail, folders and logins look right.
#
# The affected releases ran Stalwart 1.2; DarkPipe now pins v1.3, and a 1.2.4
# dump loads in 1.3.2.
# Stalwart does not promise that a dump from one version loads in another.

set -euo pipefail

CONTAINER="${STALWART_CONTAINER:-stalwart}"
SERVICE="${STALWART_SERVICE:-stalwart}"

usage() {
  cat >&2 <<EOF
Usage:
  $0 export DIR    stop the old stalwart container, back it up and dump it to DIR
  $0 import DIR    load the dump in DIR into DarkPipe's empty mail-data volume
  $0 reindex       rebuild the search index in the running DarkPipe stalwart
EOF
  exit 1
}

abs_dir() {
  mkdir -p "$1"
  (cd "$1" && pwd)
}

cmd_export() {
  local dir image
  dir="$(abs_dir "$1")"

  if ! docker container inspect "$CONTAINER" >/dev/null 2>&1; then
    echo "ERROR: there is no container named ${CONTAINER}." >&2
    echo "If you already upgraded, see docs/stalwart-1x-migration.md for finding the old volumes." >&2
    exit 1
  fi
  if [[ -e "${dir}/dump" ]]; then
    echo "ERROR: ${dir}/dump already exists. Pick an empty directory." >&2
    exit 1
  fi

  # Use the exact image the old container ran, so the dump comes from the
  # same Stalwart version that wrote the data.
  image="$(docker container inspect "$CONTAINER" --format '{{.Image}}')"
  if docker run --rm --entrypoint test "$image" -d /etc/darkpipe-stalwart; then
    echo "ERROR: ${CONTAINER} already runs DarkPipe's Stalwart 1.x image; there is nothing to export from it." >&2
    echo "If you already upgraded, see docs/stalwart-1x-migration.md for finding the old volumes." >&2
    exit 1
  fi
  echo "$image" > "${dir}/source-image.txt"

  echo "Stopping ${CONTAINER} (Stalwart has to be stopped for a consistent copy)..."
  docker stop "$CONTAINER" >/dev/null

  if ! docker run --rm --volumes-from "$CONTAINER" --user 0 --entrypoint test "$image" \
      -f /etc/stalwart/config.json; then
    echo "ERROR: ${CONTAINER} has no /etc/stalwart/config.json, so it never finished Stalwart's setup." >&2
    echo "There is no mail to move. The container is stopped; start it again with: docker start ${CONTAINER}" >&2
    exit 1
  fi

  echo "Saving a raw backup of /etc/stalwart and /var/lib/stalwart to ${dir}/volumes.tar.gz..."
  docker run --rm --volumes-from "$CONTAINER" --user 0 -v "${dir}:/backup" \
    --entrypoint tar "$image" \
    -czf /backup/volumes.tar.gz -C / etc/stalwart var/lib/stalwart

  echo "Writing Stalwart's dump to ${dir}/dump..."
  mkdir -p "${dir}/dump"
  docker run --rm --volumes-from "$CONTAINER" --user 0 -v "${dir}/dump:/export" \
    --entrypoint /usr/local/bin/stalwart "$image" \
    --config /etc/stalwart/config.json --export /export

  echo
  echo "Done. ${CONTAINER} is stopped and its volumes are untouched."
  echo "Next: upgrade DarkPipe, then run: $0 import ${dir}"
}

cmd_import() {
  local dir contents
  dir="$(abs_dir "$1")"

  if [[ ! -d "${dir}/dump" ]] || [[ -z "$(ls -A "${dir}/dump")" ]]; then
    echo "ERROR: ${dir}/dump is missing or empty. Run '$0 export ${dir}' first." >&2
    exit 1
  fi
  if docker container inspect "$CONTAINER" >/dev/null 2>&1 \
      && [[ "$(docker container inspect "$CONTAINER" --format '{{.State.Running}}')" == "true" ]]; then
    echo "ERROR: ${CONTAINER} is running. Stop it first: docker compose stop ${SERVICE}" >&2
    exit 1
  fi

  # Loading a dump into a store that already holds data is not something
  # Stalwart documents, so only an empty mail-data volume is accepted.
  contents="$(docker compose run --rm -T --no-deps --entrypoint sh "$SERVICE" \
    -c 'ls -A /var/lib/stalwart')"
  if [[ -n "$contents" ]]; then
    echo "ERROR: the mail-data volume is not empty (it holds: $(echo "$contents" | tr '\n' ' '))." >&2
    echo "The new Stalwart probably started once already. See docs/stalwart-1x-migration.md" >&2
    echo "for emptying it; nothing was changed." >&2
    exit 1
  fi

  echo "Loading the dump into mail-data..."
  docker compose run --rm -T --no-deps -v "${dir}/dump:/import:ro" \
    --entrypoint /usr/local/bin/stalwart "$SERVICE" \
    --config /etc/darkpipe-stalwart/config.json --import /import

  echo
  echo "Done. Start the stack, then run: $0 reindex"
}

cmd_reindex() {
  local due
  if [[ -z "${ADMIN_EMAIL:-}" ]]; then
    read -r -p "Admin email (ADMIN_EMAIL): " ADMIN_EMAIL
  fi
  if [[ -z "${ADMIN_PASSWORD:-}" ]]; then
    read -r -s -p "Admin password for ${ADMIN_EMAIL}: " ADMIN_PASSWORD
    echo
  fi
  due="$(date -u +%Y-%m-%dT%H:%M:%SZ)"

  # The admin password reaches the CLI through the environment, never argv.
  export STALWART_USER="$ADMIN_EMAIL" STALWART_PASSWORD="$ADMIN_PASSWORD"
  docker exec \
    -e STALWART_USER -e STALWART_PASSWORD \
    -e STALWART_URL=http://127.0.0.1:8080 -e STALWART_AUTH=basic \
    -e HOME=/tmp/darkpipe-cli \
    "$CONTAINER" stalwart-cli create Task/StoreMaintenance \
      --field maintenanceType=reindexAccounts \
      --field "status={\"@type\":\"Pending\",\"due\":\"${due}\"}"

  echo "Reindex queued. Search results fill in as it runs."
}

[[ $# -ge 1 ]] || usage
case "$1" in
  export) [[ $# -eq 2 ]] || usage; cmd_export "$2" ;;
  import) [[ $# -eq 2 ]] || usage; cmd_import "$2" ;;
  reindex) [[ $# -eq 1 ]] || usage; cmd_reindex ;;
  *) usage ;;
esac
