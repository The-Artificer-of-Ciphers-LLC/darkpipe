# Maddy Mail Server
# Official image (supports arm64, amd64)
# Documentation: https://maddy.email/
# Note: Maddy is currently beta - use with caution for production

ARG MADDY_IMAGE=foxcpp/maddy:latest
FROM ${MADDY_IMAGE}

# Declare after FROM for use in LABEL instructions
ARG VERSION=dev
ARG WEBMAIL=snappymail
ARG CALENDAR=builtin

# Install openssl for self-signed TLS certificate generation on startup
RUN apk add --no-cache openssl

# Copy default configuration and aliases outside /data so mail-data volume does not shadow them
RUN mkdir -p /etc/maddy-defaults
COPY home-device/maddy/maddy.conf /etc/maddy-defaults/maddy.conf
COPY home-device/maddy/aliases /etc/maddy-defaults/aliases

# entrypoint-wrapper.sh renders the config to /etc/maddy/maddy.conf. Point the
# maddy CLI there too, so `docker compose exec maddy maddy creds ...` manages the
# running server's users instead of reading the base image's /data/maddy.conf.
ENV MADDY_CONFIG=/etc/maddy/maddy.conf

# Copy entrypoint wrapper for setup detection, TLS cert generation, and domain templating
COPY home-device/maddy/entrypoint-wrapper.sh /entrypoint-wrapper.sh
RUN chmod +x /entrypoint-wrapper.sh

# OCI labels for container metadata
LABEL org.opencontainers.image.source=https://github.com/The-Artificer-of-Ciphers-LLC/darkpipe
LABEL org.opencontainers.image.version=${VERSION}
LABEL org.opencontainers.image.description="DarkPipe Home Device - Maddy Mail Server"
LABEL org.opencontainers.image.licenses=AGPL-3.0
LABEL org.darkpipe.webmail="${WEBMAIL}"
LABEL org.darkpipe.calendar="${CALENDAR}"

# Expose mail server ports
EXPOSE 25 587 993

# Health check — verify SMTP is accepting connections
HEALTHCHECK --interval=30s --timeout=10s --start-period=10s --retries=3 \
  CMD nc -z localhost 25 || exit 1

# Use entrypoint wrapper instead of direct maddy binary.
# Setting ENTRYPOINT clears the CMD inherited from the base image, so set the
# maddy subcommand again; without it maddy prints its usage and exits.
ENTRYPOINT ["/entrypoint-wrapper.sh"]
CMD ["run"]
