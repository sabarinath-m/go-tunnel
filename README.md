# GoTunnel

A self-hosted localhost tunnel, like ngrok, written in Go from scratch.

## How it works

```
Browser                 VPS (gotunnel server)          Your Laptop (gotunnel client)
   │                            │                                │
   │  GET abc123.example.com    │                                │
   │ ─────────────────────────► │                                │
   │                            │  WebSocket: RequestMessage     │
   │                            │ ──────────────────────────────►│
   │                            │                                │  GET localhost:3000
   │                            │                                │ ──────────────────►
   │                            │                                │ ◄──────────────────
   │                            │  WebSocket: ResponseMessage    │
   │                            │ ◄──────────────────────────────│
   │  200 OK (response body)    │                                │
   │ ◄───────────────────────── │                                │
```

## Prerequisites

- Go 1.21 or newer — [install](https://go.dev/dl/)
- A domain name, e.g. `example.com`
- A VPS (any cloud provider: DigitalOcean, Hetzner, Linode, AWS EC2…)

## Server setup (VPS)

### 1. Set a wildcard DNS record

In your DNS provider's dashboard, add an **A record**:

| Type | Name | Value |
|------|------|-------|
| A | `*` | `<your VPS IP>` |
| A | `@` | `<your VPS IP>` |

The wildcard `*` means `abc123.example.com`, `xyz789.example.com`, etc. all
resolve to your VPS.

### 2. Build and run the server

```bash
# On your VPS
git clone https://github.com/sabarinath/gotunnel
cd gotunnel
make build

# Run (ports 80 and 443 — needs root or CAP_NET_BIND_SERVICE)
sudo ./bin/server --domain example.com

# With auth token (clients must pass --token)
sudo TOKEN=mysecrettoken ./bin/server --domain example.com
```

### 3. Or use Docker

```bash
docker build -t gotunnel-server .
docker run -d \
  -p 80:80 -p 443:443 \
  -v /var/cache/gotunnel-certs:/tmp/gotunnel-certs \
  -e TOKEN=mysecrettoken \
  gotunnel-server --domain example.com
```

TLS certificates are obtained automatically from Let's Encrypt the first time
a client connects. They're cached in `/tmp/gotunnel-certs` (or the path you
pass via `--cert-dir`).

## Client usage (your laptop)

```bash
# Install
go install github.com/sabarinath/gotunnel/cmd/client@latest

# Expose localhost:3000
client --server wss://example.com/tunnel/connect --port 3000

# With auth
client --server wss://example.com/tunnel/connect --port 3000 --token mysecrettoken

# Multiple ports
client --server wss://example.com/tunnel/connect --port 3000 --port 8080
```

On success you'll see:

```
  Tunnel active: https://a3f2b1c4.example.com → localhost:3000
```

## Request inspector

Once the client is running, open **http://localhost:4040** in your browser to
see a live table of every tunneled request — method, path, status code, and
duration.

## Example curl

```bash
# Start a local echo server
python3 -m http.server 3000 &

# Start the client
client --server wss://example.com/tunnel/connect --port 3000

# Hit the public URL (copy the URL from the client output)
curl -v https://a3f2b1c4.example.com/
```

## Project structure

```
gotunnel/
├── cmd/
│   ├── server/main.go       ← server entry point (CLI flags, signal handling)
│   └── client/main.go       ← client entry point (CLI flags, multi-port)
├── internal/
│   ├── protocol/message.go  ← shared JSON message types (Request/Response/…)
│   ├── server/
│   │   ├── server.go        ← HTTP mux, WebSocket upgrade, TLS (autocert)
│   │   ├── registry.go      ← sync.Map of tunnelID→connection & requestID→channel
│   │   ├── proxy.go         ← forward HTTP to client, wait 30 s for response
│   │   └── inspector.go     ← server-side request dashboard (optional)
│   └── client/
│       ├── client.go        ← connect, register, read loop, exponential backoff
│       ├── forwarder.go     ← hit localhost, base64-encode body, build ResponseMessage
│       └── inspector.go     ← local dashboard at localhost:4040
├── Makefile
├── Dockerfile
└── README.md
```

## Make targets

```
make build   build both binaries into ./bin/
make server  go run ./cmd/server
make client  go run ./cmd/client --port 3000
make test    go test ./...
make docker  docker build -t gotunnel-server .
make clean   remove ./bin/
```

## Auth token

Set `TOKEN=<value>` on the server and pass `--token=<value>` on the client.
Connections with a missing or wrong token are rejected with an error message.

## Message protocol (WebSocket JSON)

Every message has a `"type"` field. The two most important:

**Server → Client (request to forward)**
```json
{
  "type": "request",
  "id": "3f2a1b4c-...",
  "method": "GET",
  "path": "/api/hello?foo=bar",
  "headers": { "Accept": "application/json" },
  "body": ""
}
```

**Client → Server (response from localhost)**
```json
{
  "type": "response",
  "id": "3f2a1b4c-...",
  "status": 200,
  "headers": { "Content-Type": "application/json" },
  "body": "eyJtc2ciOiJoZWxsbyJ9"
}
```

Bodies are base64-encoded so binary data (images, gzip, etc.) travels safely
through the JSON/WebSocket layer.
