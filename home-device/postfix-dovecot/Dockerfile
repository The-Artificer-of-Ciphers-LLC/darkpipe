# Postfix + Dovecot Mail Server
# Traditional split MTA (Postfix) + IMAP (Dovecot) configuration
# Documentation:
#   Postfix: http://www.postfix.org/
#   Dovecot: https://doc.dovecot.org/

# Build arguments available before FROM (for FROM image selection)
ARG TARGETARCH
ARG BASE_IMAGE=alpine:latest

FROM ${BASE_IMAGE}

# Re-declare after FROM for use in LABEL instructions
ARG VERSION=dev
ARG WEBMAIL=snappymail
ARG CALENDAR=builtin

# Install mail server components
# - postfix: MTA for SMTP inbound (25) and submission (587)
# - dovecot: IMAP server (993) and LMTP local delivery
# - dovecot-lmtpd: LMTP daemon for Postfix -> Dovecot delivery
# - dovecot-pigeonhole: Sieve for future mail filtering
# - ca-certificates: TLS certificate support
RUN apk add --no-cache \
    postfix \
    dovecot \
    dovecot-lmtpd \
    dovecot-pigeonhole-plugin \
    ca-certificates \
    openssl \
    bash

# Create vmail user for virtual mailbox ownership (UID/GID 5000)
# Virtual mailboxes don't use system users - all mail owned by vmail
# Create vmail user/group if not already present (dovecot may create them)
RUN getent group vmail >/dev/null 2>&1 || addgroup -g 5000 vmail; \
    getent passwd vmail >/dev/null 2>&1 || adduser -D -u 5000 -G vmail -h /var/mail/vhosts -s /sbin/nologin vmail

# Create virtual mailbox base directory
RUN mkdir -p /var/mail/vhosts && \
    chown -R vmail:vmail /var/mail/vhosts && \
    chmod 0755 /var/mail/vhosts

# Create directories for configuration and TLS certificates
RUN mkdir -p /etc/ssl/mail /etc/dovecot /etc/postfix-dovecot

# Copy Postfix configuration
COPY home-device/postfix-dovecot/postfix/main.cf /etc/postfix/main.cf
COPY home-device/postfix-dovecot/postfix/master.cf /etc/postfix/master.cf

# Copy Dovecot configuration
COPY home-device/postfix-dovecot/dovecot/dovecot.conf /etc/dovecot/dovecot.conf

# Snapshot default configs so tmpfs-backed /etc/postfix and /etc/dovecot can be
# populated on read_only: true container startup
RUN cp -a /etc/postfix /etc/postfix-defaults && \
    cp -a /etc/dovecot /etc/dovecot-defaults

# Copy entrypoint script
COPY home-device/postfix-dovecot/entrypoint.sh /entrypoint.sh
RUN chmod 0755 /entrypoint.sh

# OCI labels for container metadata
LABEL org.opencontainers.image.source=https://github.com/The-Artificer-of-Ciphers-LLC/darkpipe
LABEL org.opencontainers.image.version=${VERSION}
LABEL org.opencontainers.image.description="DarkPipe Home Device - Postfix+Dovecot Mail Server"
LABEL org.opencontainers.image.licenses=AGPL-3.0
LABEL org.darkpipe.webmail="${WEBMAIL}"
LABEL org.darkpipe.calendar="${CALENDAR}"

# Expose mail server ports
EXPOSE 25 587 993

# Health check — verify SMTP is accepting connections
HEALTHCHECK --interval=30s --timeout=10s --start-period=10s --retries=3 \
  CMD nc -z localhost 25 || exit 1

# Run entrypoint script
CMD ["/entrypoint.sh"]
