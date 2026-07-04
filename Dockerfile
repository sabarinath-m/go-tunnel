# ── Stage 1: Build ────────────────────────────────────────────────────────────
# We use the official Go Alpine image as our build environment.
# "alpine" keeps the image small (about 300 MB) while still providing a full
# shell and compiler.
FROM golang:1.21-alpine AS builder

# Install git (needed by `go get` to fetch dependencies from VCS).
RUN apk add --no-cache git

# Set the working directory inside the container.
WORKDIR /src

# Copy dependency files first so Docker can cache this layer.
# If only source code changes (not go.mod/go.sum), this step is skipped.
COPY go.mod go.sum ./
RUN go mod download

# Now copy the rest of the source code.
COPY . .

# Compile the server binary.
# CGO_ENABLED=0  → pure Go binary, no C dependencies
# -ldflags "-s -w" → strip debug info and symbol table (smaller binary)
RUN CGO_ENABLED=0 GOOS=linux go build \
    -ldflags="-s -w" \
    -o /out/server \
    ./cmd/server


# ── Stage 2: Runtime ──────────────────────────────────────────────────────────
# We use Alpine (not scratch) because autocert needs a CA certificate bundle
# to verify Let's Encrypt's chain. Alpine includes ca-certificates.
FROM alpine:3.19

# Install CA certificates so TLS (including autocert) works correctly.
RUN apk add --no-cache ca-certificates

# Create a non-root user to run the server. Running as root is a security risk.
RUN addgroup -S gotunnel && adduser -S gotunnel -G gotunnel

# Copy only the compiled binary from the build stage.
COPY --from=builder /out/server /app/server

# Ports 80 (HTTP redirect + ACME challenge) and 443 (HTTPS tunnel traffic).
EXPOSE 80 443

# Run as the non-root user.
USER gotunnel

# The binary is the entry point. Override CMD to pass flags, e.g.:
#   docker run gotunnel-server --domain example.com
ENTRYPOINT ["/app/server"]
