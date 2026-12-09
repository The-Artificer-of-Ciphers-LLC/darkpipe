# Stalwart Mail Server (Stalwart 1.x)
# Official multi-arch image (supports arm64, amd64)
# Documentation: https://stalw.art/docs/
#
# Stalwart 1.x keeps only the data store in its config.json. Every other setting (domain, listeners, relay route, milter, admin account) lives
# in the data store. The entrypoint wrapper applies DarkPipe's settings from
# plan.ndjson.tmpl with stalwart-cli whenever they change.

ARG STALWART_IMAGE=stalwartlabs/stalwart:v1.2
ARG STALWART_CLI_IMAGE=stalwartlabs/cli:2.0

FROM ${STALWART_CLI_IMAGE} AS cli

FROM ${STALWART_IMAGE}

# Declare after FROM for use in LABEL instructions
ARG VERSION=dev
ARG WEBMAIL=snappymail
ARG CALENDAR=builtin

# Runs as root inside the container, like the Maddy and Postfix+Dovecot images:
# binding ports 25, 587 and 993 needs NET_BIND_SERVICE, which Docker only gives
# to root when the compose file drops every other capability.
USER root

COPY --from=cli /usr/local/bin/stalwart-cli /usr/local/bin/stalwart-cli

# Kept outside /etc/stalwart: the upstream image declares that path a volume,
# and Compose carries volume contents over when it recreates a container, so a
# newer config.json in an updated image would never be seen.
COPY home-device/stalwart/config.json /etc/darkpipe-stalwart/config.json
COPY home-device/stalwart/plan.ndjson.tmpl /etc/darkpipe-stalwart/plan.ndjson.tmpl
COPY home-device/stalwart/entrypoint-wrapper.sh /entrypoint-wrapper.sh

# The data directory is owned by root because the container runs without
# CAP_DAC_OVERRIDE and CAP_CHOWN.
RUN chmod 0755 /entrypoint-wrapper.sh /usr/local/bin/stalwart-cli && \
    chmod 0644 /etc/darkpipe-stalwart/config.json /etc/darkpipe-stalwart/plan.ndjson.tmpl && \
    mkdir -p /var/lib/stalwart && \
    chown -R root:root /etc/darkpipe-stalwart /var/lib/stalwart && \
    chmod 0700 /var/lib/stalwart

# OCI labels for container metadata
LABEL org.opencontainers.image.source=https://github.com/The-Artificer-of-Ciphers-LLC/darkpipe
LABEL org.opencontainers.image.version=${VERSION}
LABEL org.opencontainers.image.description="DarkPipe Home Device - Stalwart Mail Server"
LABEL org.opencontainers.image.licenses=AGPL-3.0
LABEL org.darkpipe.webmail="${WEBMAIL}"
LABEL org.darkpipe.calendar="${CALENDAR}"

VOLUME ["/var/lib/stalwart"]

# Expose mail server ports
EXPOSE 25 587 993 8080

# Health check: the HTTP listener answers once Stalwart is up
HEALTHCHECK --interval=30s --timeout=10s --start-period=60s --retries=3 \
  CMD curl --silent --fail http://127.0.0.1:8080/healthz/live || exit 1

ENTRYPOINT ["/entrypoint-wrapper.sh"]
