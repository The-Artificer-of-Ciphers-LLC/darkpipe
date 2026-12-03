# DarkPipe Profile Server Dockerfile
# Multi-stage build for profile generation service
# Build context: repository root (.)

# Stage 1: Builder
ARG GO_IMAGE=golang:1.26-alpine
ARG BASE_IMAGE=alpine:latest
FROM ${GO_IMAGE} AS builder

WORKDIR /build

# Install build dependencies
RUN apk add --no-cache git

# Copy root module (profiles depends on it via replace directive)
COPY go.mod go.sum ./
RUN go mod download

# Copy profiles module
COPY home-device/profiles/go.mod home-device/profiles/go.sum ./home-device/profiles/

# Copy all source (root module + profiles module)
COPY . .

# Build binary with optimization flags
ARG TARGETARCH
RUN cd home-device/profiles && \
    CGO_ENABLED=0 GOOS=linux GOARCH=${TARGETARCH} \
    go build -ldflags="-s -w" -o /profile-server ./cmd/profile-server/

# Stage 2: Runtime
FROM ${BASE_IMAGE}

ARG VERSION=dev

# Add ca-certificates for HTTPS requests and create nonroot user
RUN apk add --no-cache ca-certificates wget && \
    adduser -D -u 10001 nonroot

WORKDIR /app

# Copy binary from builder
COPY --from=builder /profile-server /app/profile-server

# Copy templates and static assets
COPY --from=builder /build/home-device/profiles/cmd/profile-server/templates /app/templates
COPY --from=builder /build/home-device/profiles/cmd/profile-server/static /app/static

# OCI labels
LABEL org.opencontainers.image.source="https://github.com/The-Artificer-of-Ciphers-LLC/darkpipe"
LABEL org.opencontainers.image.version="${VERSION}"
LABEL org.opencontainers.image.description="DarkPipe Profile Server - Device onboarding and profile generation"
LABEL org.opencontainers.image.licenses="AGPL-3.0"

# Run as nonroot user
USER nonroot

# Expose profile server port
EXPOSE 8090

# Health check
HEALTHCHECK --interval=30s --timeout=10s --retries=3 \
    CMD wget --quiet --tries=1 --spider http://localhost:8090/health/live || exit 1

# Run the profile server
ENTRYPOINT ["/app/profile-server"]
