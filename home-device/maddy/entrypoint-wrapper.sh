#!/bin/sh
set -e

echo "DarkPipe Maddy entrypoint wrapper starting..."

# ============================================================================
# Setup Detection
# ============================================================================

# Check for DarkPipe setup configuration
if [ -f "/config/.darkpipe-configured" ]; then
  # Load generated environment from setup script
  [ -f "/config/home.env" ] && . /config/home.env
fi

# ============================================================================
# Docker Secrets Support (_FILE suffix convention)
# ============================================================================

# Read secret from file if _FILE variant is set
for var in ADMIN_PASSWORD DKIM_PRIVATE_KEY; do
  file_var="${var}_FILE"
  eval file_path="\$$file_var"
  if [ -n "$file_path" ] && [ -f "$file_path" ]; then
    eval export "$var=\$(cat \"\$file_path\" | tr -d '\n')"
  fi
done

# ============================================================================
# Validate Required Configuration
# ============================================================================

if [ -z "$MAIL_DOMAIN" ]; then
  echo "━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━"
  echo "⚠️  DarkPipe setup has not been run"
  echo "━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━"
  echo ""
  echo "Please run the setup script first or set required environment variables."
  echo ""
  echo "If you have the darkpipe-setup binary:"
  echo "  ./darkpipe-setup"
  echo ""
  exit 1
fi

# ============================================================================
# Runtime Configuration, TLS Certificates, and Aliases
# ============================================================================

MAIL_HOSTNAME="${MAIL_HOSTNAME:-mail.${MAIL_DOMAIN}}"
export MAIL_HOSTNAME

# Convert comma-separated MAIL_DOMAIN (if any) to space-separated for Maddy
LOCAL_DOMAINS=$(printf '%s' "$MAIL_DOMAIN" | tr ',' ' ' | tr -s ' ')

# Generate self-signed TLS certificate if missing
if [ ! -f /data/tls/cert.pem ] || [ ! -f /data/tls/key.pem ]; then
  echo "Generating self-signed TLS certificate for ${MAIL_HOSTNAME}..."
  mkdir -p /data/tls
  openssl req -x509 -nodes -days 365 -newkey ec -pkeyopt ec_paramgen_curve:secp384r1 -sha384 \
    -keyout /data/tls/key.pem \
    -out /data/tls/cert.pem \
    -subj "/C=US/ST=State/L=City/O=DarkPipe/CN=${MAIL_HOSTNAME}" \
    2>/dev/null
  chmod 0600 /data/tls/key.pem
  chmod 0644 /data/tls/cert.pem
fi

# Ensure aliases and accounts files exist in /data (not shadowed by volume mount)
if [ ! -f /data/aliases ] && [ -f /etc/maddy-defaults/aliases ]; then
  cp /etc/maddy-defaults/aliases /data/aliases
fi
if [ ! -f /data/accounts ]; then
  touch /data/accounts
fi

# Render maddy.conf into writable tmpfs with parameterized local_domains
RENDERED_CONF="/etc/maddy/maddy.conf"
if [ ! -d /etc/maddy ]; then
  mkdir -p /etc/maddy 2>/dev/null || RENDERED_CONF="/tmp/maddy.conf"
fi
sed "s|^\$(local_domains) = .*|\$(local_domains) = ${LOCAL_DOMAINS}|" \
  /etc/maddy-defaults/maddy.conf > "$RENDERED_CONF"

# ============================================================================
# Start Maddy Mail Server
# ============================================================================

echo "Starting Maddy for domain(s): ${LOCAL_DOMAINS} (hostname: ${MAIL_HOSTNAME})"

# Execute the original maddy binary with rendered config
exec /bin/maddy -config "$RENDERED_CONF" "$@"
