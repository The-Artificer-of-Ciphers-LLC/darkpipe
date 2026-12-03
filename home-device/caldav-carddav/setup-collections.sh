#!/usr/bin/env bash
# DarkPipe Radicale Collection Setup Script
# Creates default calendar and address book for users
# Usage: ./setup-collections.sh <username> [--shared]
#   <username>: Create default personal calendar and address book for this user (e.g., alice@example.com)
#   --shared: Also create shared family calendar and address book (run once on initial setup)

set -euo pipefail

COLLECTIONS_DIR="${COLLECTIONS_DIR:-/data/collections/collection-root}"
RADICALE_CONTAINER="${RADICALE_CONTAINER:-radicale}"

usage() {
    echo "Usage: $0 <username> [--shared]"
    echo ""
    echo "  <username>    Create default calendar and address book for this user"
    echo "  --shared      Also create shared family calendar and address book"
    echo ""
    echo "Examples:"
    echo "  $0 alice@example.com          # Create personal collections for alice"
    echo "  $0 alice@example.com --shared # Create personal + shared collections"
    echo ""
    echo "Environment:"
    echo "  COLLECTIONS_DIR     Base directory for collections (default: /data/collections/collection-root)"
    echo "  RADICALE_CONTAINER  Container name when running from host (default: radicale)"
    exit 1
}

write_collection_props() {
    local target_dir="$1"
    local props_json="$2"

    # Run locally if /data/collections exists (inside container) or COLLECTIONS_DIR was customized
    if [ -d "/data/collections" ] || [ "$COLLECTIONS_DIR" != "/data/collections/collection-root" ]; then
        mkdir -p "$target_dir"
        printf '%s\n' "$props_json" > "${target_dir}/.Radicale.props"
        return
    fi

    # Otherwise execute inside the running radicale container
    if ! command -v docker >/dev/null 2>&1; then
        echo "Error: /data/collections not found locally and docker command not available." >&2
        exit 1
    fi
    if ! docker ps --format '{{.Names}}' | grep -qx "$RADICALE_CONTAINER"; then
        echo "Error: Container '${RADICALE_CONTAINER}' is not running. Start Radicale or set COLLECTIONS_DIR." >&2
        exit 1
    fi

    docker exec -i "$RADICALE_CONTAINER" sh -c 'mkdir -p "$1" && cat > "$1/.Radicale.props"' _ "$target_dir" <<EOF
${props_json}
EOF
}

create_calendar() {
    local user="$1"
    local calendar_dir="${COLLECTIONS_DIR}/${user}/calendar.ics"

    write_collection_props "$calendar_dir" '{"tag": "VCALENDAR", "{DAV:}displayname": "My Calendar", "{urn:ietf:params:xml:ns:caldav}supported-calendar-component-set": "VEVENT,VTODO,VJOURNAL"}'

    echo "Created calendar for ${user}"
}

create_addressbook() {
    local user="$1"
    local contacts_dir="${COLLECTIONS_DIR}/${user}/contacts.vcf"

    write_collection_props "$contacts_dir" '{"tag": "VADDRESSBOOK", "{DAV:}displayname": "My Contacts"}'

    echo "Created address book for ${user}"
}

create_shared_calendar() {
    local shared_dir="${COLLECTIONS_DIR}/shared/family-calendar.ics"

    write_collection_props "$shared_dir" '{"tag": "VCALENDAR", "{DAV:}displayname": "Family Calendar", "{urn:ietf:params:xml:ns:caldav}supported-calendar-component-set": "VEVENT,VTODO,VJOURNAL"}'

    echo "Created shared family calendar"
}

create_shared_addressbook() {
    local shared_dir="${COLLECTIONS_DIR}/shared/family-contacts.vcf"

    write_collection_props "$shared_dir" '{"tag": "VADDRESSBOOK", "{DAV:}displayname": "Family Contacts"}'

    echo "Created shared family address book"
}

# Parse arguments
if [ $# -eq 0 ]; then
    usage
fi

USERNAME="$1"
CREATE_SHARED=false

shift
while [ $# -gt 0 ]; do
    case "$1" in
        --shared)
            CREATE_SHARED=true
            shift
            ;;
        *)
            echo "Unknown option: $1"
            usage
            ;;
    esac
done

# Validate username format (basic check for email-like string)
if [[ ! "$USERNAME" =~ ^[^@]+@[^@]+$ ]]; then
    echo "Error: Username must be in email format (user@domain)"
    exit 1
fi

# Create personal collections
echo "Creating collections for ${USERNAME}..."
create_calendar "$USERNAME"
create_addressbook "$USERNAME"

# Create shared collections if requested
if [ "$CREATE_SHARED" = true ]; then
    echo "Creating shared collections..."
    create_shared_calendar
    create_shared_addressbook
fi

echo "Done!"
