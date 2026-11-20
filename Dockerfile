# Multi-stage Dockerfile for Quorum Agent Service
# Produces a minimal, secure, non-root static binary container

# Build stage
FROM golang:1.24-alpine AS builder

WORKDIR /app

# Install git and ca-certificates
RUN apk add --no-cache ca-certificates git

# Cache Go modules
COPY go.mod ./
# (go.sum will be copied if/when dependencies are added)
RUN if [ -f go.sum ]; then cp go.sum ./; fi

# Copy full source tree
COPY . .

# Compile statically linked Linux binary
RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build \
    -ldflags="-w -s" \
    -o /bin/quorum-server \
    ./agent/cmd/spike-server

# Final runtime stage
FROM alpine:3.21

# Install CA certificates for outbound HTTPS calls (Atlassian JWKS and Jira API)
RUN apk add --no-cache ca-certificates tzdata

# Create non-root user
RUN addgroup -S quorum && adduser -S quorum -G quorum

USER quorum:quorum
WORKDIR /home/quorum

# Copy compiled binary from builder
COPY --from=builder /bin/quorum-server /usr/local/bin/quorum-server

# Default port
ENV PORT=3000
EXPOSE 3000

# Health check
HEALTHCHECK --interval=30s --timeout=5s --start-period=5s --retries=3 \
    CMD wget -q --spider http://127.0.0.1:${PORT}/healthz || exit 1

ENTRYPOINT ["/usr/local/bin/quorum-server"]
