# GoTunnel — How It Works

A deep dive into the network model, Go implementation, and how to run everything locally.

---

## What is this?

GoTunnel is a self-hosted version of ngrok. It lets you take a local HTTP server
running on your laptop (`localhost:3000`) and make it accessible on the internet
via a public URL (`https://abc123.example.com`).

The problem it solves: your laptop is behind a router/NAT. The internet can't
reach it directly. GoTunnel solves this by having the client (your laptop)
open an outbound connection to a public server, and all traffic flows through
that persistent connection.

---

## How to run it locally (no VPS needed)

You need **four terminals**.

### Terminal 1 — Start the tunnel server
```bash
cd /Users/sabarinath/personal-pjts/gotunnel
go run ./cmd/server --port 8080
```
This starts the server on `localhost:8080` in plain HTTP mode (no TLS, no domain needed).

### Terminal 2 — Start a dummy local service
```bash
python3 -m http.server 3000
```
This is the "app" you want to expose. Any HTTP server on port 3000 works.

### Terminal 3 — Start the tunnel client
```bash
go run ./cmd/client --server ws://localhost:8080/tunnel/connect --port 3000
```
The client connects to the server and registers. It will print a tunnel ID like:
```
Tunnel active: http://c9fd5e32.localhost:8080 → localhost:3000
```

### Terminal 4 — Send a test request
Because `c9fd5e32.localhost` won't resolve in DNS on your machine, use curl with
a `Host` header to fake the subdomain:
```bash
curl -H "Host: c9fd5e32.localhost" http://localhost:8080/
```
Replace `c9fd5e32` with the ID printed by the client.

### Inspector dashboard
Open **http://localhost:4040** in your browser. Shows every tunneled request live.

### Makefile shortcuts
```bash
make server   # same as Terminal 1
make client   # same as Terminal 3 (assumes server is already running)
make test     # run all tests
make build    # compile ./bin/server and ./bin/client
```

---

## The request flow, step by step

```
curl                   Server (:8080)              Client              python3 (:3000)
 │                          │                         │                      │
 │  GET /  Host:abc.local   │                         │                      │
 │ ───────────────────────► │                         │                      │
 │                          │  WS: RequestMessage     │                      │
 │                          │ ───────────────────────►│                      │
 │                          │                         │  GET localhost:3000/ │
 │                          │                         │ ────────────────────►│
 │                          │                         │ ◄────────────────────│
 │                          │  WS: ResponseMessage    │                      │
 │                          │ ◄───────────────────────│                      │
 │  200 OK                  │                         │                      │
 │ ◄────────────────────────│                         │                      │
```

The WebSocket connection is opened **by the client**, not the server. This is the
key trick — it bypasses NAT because the client initiates the outbound connection.

---

## The message protocol

Every WebSocket message is a JSON object with a `"type"` field.
Defined in [internal/protocol/message.go](internal/protocol/message.go).

### Handshake (once, on connect)

**Client → Server**
```json
{ "type": "register", "token": "optional-auth-token" }
```

**Server → Client**
```json
{ "type": "registered", "tunnel_id": "c9fd5e32" }
```

### Per request (repeats for every HTTP request)

**Server → Client** (when a browser hits the tunnel URL)
```json
{
  "type": "request",
  "id":   "3f2a1b4c-...",
  "method": "GET",
  "path": "/api/hello?foo=bar",
  "headers": { "Accept": "application/json" },
  "body": ""
}
```

**Client → Server** (after hitting localhost)
```json
{
  "type": "response",
  "id":   "3f2a1b4c-...",
  "status": 200,
  "headers": { "Content-Type": "text/html" },
  "body": "PGh0bWw+..."
}
```

The `id` field ties a response back to its request. Bodies are **base64-encoded**
so binary data (images, gzip, etc.) travels safely through JSON.

---

## Go implementation: the interesting parts

### 1. WebSocket (`gorilla/websocket`)

A normal HTTP connection is request/response and then closed. WebSocket is a
persistent, bidirectional channel over the same TCP connection. The server
upgrades an incoming HTTP request to WebSocket using:

```go
// internal/server/server.go
conn, err := upgrader.Upgrade(w, r, nil)
```

After this, both sides can send messages at any time — not just in response to
each other. This is how the server can push a `RequestMessage` to the client
whenever a browser request arrives.

### 2. The registry — matching responses to requests (`sync.Map`)

When a browser hits the tunnel, the server has an HTTP handler waiting for a
response to write back. But the response comes over the WebSocket, on a
completely different goroutine. How does the HTTP handler get the response?

**Answer: a channel per request.**

```go
// internal/server/registry.go
type Registry struct {
    tunnels sync.Map   // tunnelID → *tunnelEntry (connected clients)
    pending sync.Map   // requestID → chan ResponseMessage (waiting HTTP handlers)
}
```

Flow:
1. HTTP handler creates a channel: `respCh := make(chan ResponseMessage, 1)`
2. Stores it: `registry.AddPending(requestID, respCh)`
3. Sends the `RequestMessage` to the client over WebSocket
4. Blocks: `resp := <-respCh` (with a 30s timeout)
5. WebSocket read goroutine receives the `ResponseMessage` and calls
   `registry.DeliverResponse(resp)` which finds the channel and sends to it
6. HTTP handler unblocks and writes the response to the browser

`sync.Map` is used instead of a regular `map` because multiple goroutines
(one per in-flight request) read and write it concurrently.

### 3. Goroutines — concurrency model

**Server side** — one goroutine per connected client:
- The `handleTunnelConnect` handler runs in its own goroutine (Go's HTTP server
  does this automatically). It reads `ResponseMessage`s in a loop.
- Each incoming HTTP request (browser → server) also runs in its own goroutine.
  All these goroutines communicate via the `pending` channels in the registry.

**Client side** — one goroutine per port, plus a write-only goroutine:
```go
// internal/client/client.go
writeCh := make(chan ResponseMessage, 32)

// One goroutine owns all writes to the WebSocket
go func() {
    for resp := range writeCh {
        conn.WriteJSON(resp)
    }
}()

// Main loop reads requests and dispatches each in a new goroutine
for {
    conn.ReadJSON(&req)
    go func(r RequestMessage) {
        resp := fwd.Forward(ctx, r)  // hit localhost
        writeCh <- resp              // hand off to writer
    }(req)
}
```

`conn.WriteJSON` is **not safe for concurrent use** — if two goroutines called
it at the same time the WebSocket stream would be corrupted. The write channel
pattern ensures only one goroutine ever writes, while many goroutines can
forward requests to localhost in parallel.

### 4. Exponential backoff (reconnection)

If the server goes down, the client doesn't crash — it retries with increasing
delays (1s → 2s → 4s → ... → 30s max):

```go
// internal/client/client.go
backoff := time.Second
for {
    err := runTunnel(ctx, cfg, port, inspector)
    if err == nil { return } // clean shutdown, don't retry

    time.Sleep(backoff)
    backoff = min(backoff*2, 30*time.Second)
}
```

### 5. context.Context — cancellation

Every blocking operation (WebSocket dial, HTTP request, channel wait) receives a
`context.Context`. When the user presses Ctrl+C:

1. `signal.NotifyContext` cancels the root context
2. The cancellation propagates to every goroutine via `ctx.Done()`
3. Everything shuts down cleanly without goroutine leaks

```go
// cmd/client/main.go
ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
defer stop()
c.Run(ctx) // all goroutines inside watch ctx.Done()
```

### 6. Autocert — automatic TLS (production only)

In production (VPS) mode, the server uses `golang.org/x/crypto/acme/autocert`
to get Let's Encrypt certificates automatically. The first time a browser hits
`abc123.example.com`, autocert requests a certificate from Let's Encrypt, proves
ownership via HTTP-01 challenge, and caches the cert on disk. No manual cert
management needed.

In dev mode (`--port 8080`), this is skipped entirely and plain HTTP is used.

### 7. The inspector — polling vs. WebSocket

The dashboard at `localhost:4040` is a simple polling setup:
- The page loads HTML + JavaScript
- Every 1 second, the JS calls `fetch('/entries')` to get a JSON array
- The page re-renders the table

No WebSocket needed here because the data is low-frequency and slight staleness
is fine. The `sync.RWMutex` in the inspector allows many concurrent reads
(the poll requests) without blocking each other, while writes (new requests
arriving) take an exclusive lock briefly.

---

## File map

```
cmd/
  server/main.go      CLI flags (--domain, --port), signal handling, starts server
  client/main.go      CLI flags (--server, --port, --token), starts client

internal/
  protocol/
    message.go        All JSON message types shared between server and client

  server/
    server.go         HTTP mux, WebSocket upgrade, dev vs prod mode (TLS)
    registry.go       sync.Map of tunnelID→connection and requestID→channel
    proxy.go          Receives HTTP request, sends to client, waits for response
    inspector.go      Server-side request log + HTML dashboard

  client/
    client.go         Connect, register, read loop, exponential backoff
    forwarder.go      Hit localhost, base64-encode body, build ResponseMessage
    inspector.go      Local dashboard at localhost:4040
```

---

## Command reference

### Server flags
| Flag | Default | Description |
|------|---------|-------------|
| `--port` | 0 (off) | Run plain HTTP on this port. Use for local dev. |
| `--domain` | `localhost` | Base domain for tunnel subdomains. |
| `--cert-dir` | `/tmp/gotunnel-certs` | Where Let's Encrypt certs are cached. |
| `TOKEN=secret` (env) | (none) | Require this token from all clients. |

### Client flags
| Flag | Default | Description |
|------|---------|-------------|
| `--server` | `wss://localhost:8443/...` | WebSocket URL of the tunnel server. |
| `--port` | 3000 | Local port to expose. Repeat for multiple ports. |
| `--token` | (none) | Auth token, must match server's `TOKEN` env var. |

### Local dev (use `ws://`, not `wss://`)
```bash
# Server
go run ./cmd/server --port 8080

# Client
go run ./cmd/client --server ws://localhost:8080/tunnel/connect --port 3000

# Test (replace c9fd5e32 with ID from client output)
curl -H "Host: c9fd5e32.localhost" http://localhost:8080/
```

### Production (VPS with real domain)
```bash
# Server (needs root for port 443)
sudo TOKEN=secret go run ./cmd/server --domain example.com

# Client
go run ./cmd/client --server wss://example.com/tunnel/connect --port 3000 --token secret
```
