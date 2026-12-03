#!/bin/sh
set -e

echo "DarkPipe Stalwart entrypoint wrapper starting..."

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
# Start Stalwart Mail Server
# ============================================================================

echo "Starting Stalwart for domain: ${MAIL_DOMAIN}"

# Detect Stalwart binary (v1.x uses stalwart, v0.15 uses stalwart-mail)
if [ -x /usr/local/bin/stalwart ]; then
  STALWART_BIN="/usr/local/bin/stalwart"
elif [ -x /usr/local/bin/stalwart-mail ]; then
  STALWART_BIN="/usr/local/bin/stalwart-mail"
else
  echo "ERROR: Neither /usr/local/bin/stalwart nor /usr/local/bin/stalwart-mail found" >&2
  exit 1
fi

# Execute the Stalwart binary; default to our config path if no args were passed
if [ $# -eq 0 ]; then
  exec "$STALWART_BIN" --config /opt/stalwart-mail/etc/config.toml
else
  exec "$STALWART_BIN" "$@"
fi
