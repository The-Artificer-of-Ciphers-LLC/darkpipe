# DarkPipe Cloud Relay - Multi-stage Docker build
#
# Stage 1: Build the Go relay daemon
# Stage 2: Runtime container with Postfix + relay daemon + WireGuard tools
#
# Target size: <50MB (Alpine base ~5MB + Postfix ~15MB + wireguard-tools ~5MB + Go binary ~3-5MB + gettext ~2MB = ~30-35MB)

ARG GO_IMAGE=golang:1.26-alpine
FROM ${GO_IMAGE} AS builder

# Build arguments for multi-architecture support
ARG TARGETARCH
ARG VERSION=dev

WORKDIR /build

# Copy go.mod and go.sum first for better layer caching
COPY go.mod go.sum ./
RUN go mod download

# Copy source code
COPY . .

# Build relay daemon (static binary with stripped symbols, reproducible build)
RUN CGO_ENABLED=0 GOOS=linux GOARCH=${TARGETARCH} go build -trimpath -ldflags="-s -w" -o relay-daemon ./cloud-relay/cmd/relay

# Optional: UPX compression if binary exceeds 5MB (uncomment to enable)
# RUN apk add --no-cache upx && upx --best relay-daemon

# Stage 2: Runtime
ARG BASE_IMAGE=alpine:latest
FROM ${BASE_IMAGE}

# Build arguments for OCI labels
ARG VERSION=dev

# Install Postfix, WireGuard tools, CA certificates, gettext, and netcat for health checks
# Use --no-cache to avoid storing the apk cache layer (~20MB savings)
RUN apk add --no-cache \
    postfix \
    postfix-doc \
    ca-certificates \
    wireguard-tools \
    gettext \
    netcat-openbsd \
    && postfix set-permissions \
    && postfix check \
    && apk del --no-cache postfix-doc

# Copy relay daemon binary from builder
COPY --from=builder /build/relay-daemon /usr/local/bin/relay-daemon

# Copy Postfix configuration files
COPY cloud-relay/postfix-config/main.cf /etc/postfix/main.cf.template
COPY cloud-relay/postfix-config/master.cf /etc/postfix/master.cf
COPY cloud-relay/postfix-config/transport /etc/postfix/transport.template

# Preserve /etc/postfix defaults (including templates) for read_only tmpfs mount
RUN cp -a /etc/postfix /etc/postfix-defaults

# Copy entrypoint script
COPY cloud-relay/entrypoint.sh /entrypoint.sh
RUN chmod +x /entrypoint.sh

# OCI labels for container metadata
LABEL org.opencontainers.image.source=https://github.com/The-Artificer-of-Ciphers-LLC/darkpipe
LABEL org.opencontainers.image.version=${VERSION}
LABEL org.opencontainers.image.description="DarkPipe Cloud Relay - Ephemeral SMTP relay with WireGuard/mTLS transport"
LABEL org.opencontainers.image.licenses=AGPL-3.0

# Expose SMTP port
EXPOSE 25

# Health check using netcat (more reliable for container orchestrators)
HEALTHCHECK --interval=30s --timeout=10s --start-period=10s --retries=3 \
  CMD nc -z localhost 25 || exit 1

ENTRYPOINT ["/entrypoint.sh"]
