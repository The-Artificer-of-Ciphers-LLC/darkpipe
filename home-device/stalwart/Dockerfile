# Stalwart Mail Server
# Official multi-arch image (supports arm64, amd64)
# Documentation: https://stalw.art/

ARG STALWART_IMAGE=stalwartlabs/stalwart:latest
FROM ${STALWART_IMAGE}

# Declare after FROM for use in LABEL instructions
ARG VERSION=dev
ARG WEBMAIL=snappymail
ARG CALENDAR=builtin

# stalwartlabs/stalwart:latest (v1.2.2+) runs as non-root USER stalwart and includes curl.
# Switch to root temporarily to prepare directories, copy configs, and set ownership.
USER root

RUN mkdir -p /opt/stalwart-mail/etc /opt/stalwart-mail/data /etc/stalwart /var/lib/stalwart

# Copy custom configuration
COPY home-device/stalwart/config.toml /opt/stalwart-mail/etc/config.toml

# Copy entrypoint wrapper for setup detection and secrets support
COPY home-device/stalwart/entrypoint-wrapper.sh /entrypoint-wrapper.sh
RUN chmod +x /entrypoint-wrapper.sh && \
    chown -R stalwart:stalwart /opt/stalwart-mail /etc/stalwart /var/lib/stalwart

# OCI labels for container metadata
LABEL org.opencontainers.image.source=https://github.com/The-Artificer-of-Ciphers-LLC/darkpipe
LABEL org.opencontainers.image.version=${VERSION}
LABEL org.opencontainers.image.description="DarkPipe Home Device - Stalwart Mail Server"
LABEL org.opencontainers.image.licenses=AGPL-3.0
LABEL org.darkpipe.webmail="${WEBMAIL}"
LABEL org.darkpipe.calendar="${CALENDAR}"

# Switch back to non-root stalwart user
USER stalwart

# Expose mail server ports
EXPOSE 25 587 993 8080

# Health check — verify HTTP management interface is responding
HEALTHCHECK --interval=30s --timeout=10s --start-period=10s --retries=3 \
  CMD curl --silent --fail http://localhost:8080/healthz/live || curl --silent --fail http://localhost:8080/ || exit 1

# Use entrypoint wrapper instead of direct stalwart-mail binary
ENTRYPOINT ["/entrypoint-wrapper.sh"]
