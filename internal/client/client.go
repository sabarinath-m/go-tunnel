package client

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"github.com/gorilla/websocket"
	"github.com/sabarinath/gotunnel/internal/protocol"
)

// Config holds everything the tunnel client needs to start up.
type Config struct {
	// ServerURL is the WebSocket URL of the tunnel server,
	// e.g. "wss://example.com/tunnel/connect".
	ServerURL string

	// Token is the optional auth token. Send it in the RegisterMessage.
	// Leave empty if the server doesn't require auth.
	Token string

	// Ports is the list of local ports to open tunnels for.
	// Each port gets its own WebSocket connection and tunnel ID.
	// For a simple setup this will be just one port, e.g. [3000].
	Ports []int
}

// Client manages one or more tunnel connections, one per port in Config.Ports.
// It handles connecting, registering, message routing, and reconnection.
type Client struct {
	config    Config
	inspector *Inspector
}

// NewClient creates a Client with the given config.
func NewClient(cfg Config) *Client {
	return &Client{
		config:    cfg,
		inspector: NewInspector(cfg.Ports),
	}
}

// Run starts all tunnels and blocks until the context is cancelled.
// It starts one goroutine per port; if a goroutine's tunnel drops,
// it reconnects with exponential backoff.
//
// Run also starts the inspector HTTP server on :4040 so you can watch
// live traffic in your browser.
func (c *Client) Run(ctx context.Context) error {
	// Start the request inspector dashboard on localhost:4040.
	go c.inspector.Serve(ctx)

	// Start one tunnel per configured port.
	done := make(chan struct{}, len(c.config.Ports))
	for _, port := range c.config.Ports {
		port := port // capture for goroutine
		go func() {
			defer func() { done <- struct{}{} }()
			runTunnelWithBackoff(ctx, c.config, port, c.inspector)
		}()
	}

	// Wait until the context is cancelled, then let all goroutines wind down.
	<-ctx.Done()
	slog.Info("shutting down client")
	// Wait for all tunnel goroutines to finish.
	for range c.config.Ports {
		<-done
	}
	return nil
}

// runTunnelWithBackoff connects to the server for one port and keeps
// reconnecting on failure using exponential backoff (1s, 2s, 4s, … up to 30s).
//
// It loops until the context is cancelled (e.g. user presses Ctrl+C).
func runTunnelWithBackoff(ctx context.Context, cfg Config, port int, inspector *Inspector) {
	backoff := time.Second // start with 1-second wait between retries
	const maxBackoff = 30 * time.Second

	for {
		// Try to connect and run. This call blocks until the connection drops.
		err := runTunnel(ctx, cfg, port, inspector)
		if err == nil {
			// A nil error means we exited because the context was cancelled —
			// no need to reconnect.
			return
		}

		slog.Error("tunnel connection lost, will retry",
			"port", port, "err", err, "backoff", backoff)

		// Wait before retrying, but respect context cancellation.
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}

		// Double the backoff for next time, up to the maximum.
		backoff *= 2
		if backoff > maxBackoff {
			backoff = maxBackoff
		}
	}
}

// runTunnel manages a single WebSocket connection for one port.
// It:
//  1. Dials the server.
//  2. Sends a RegisterMessage.
//  3. Reads the RegisteredMessage and prints the tunnel URL.
//  4. Loops: reads RequestMessages, dispatches them to the forwarder,
//     sends ResponseMessages back.
//
// Returns nil only if the context was cancelled. Returns an error if the
// connection was lost unexpectedly.
func runTunnel(ctx context.Context, cfg Config, port int, inspector *Inspector) error {
	slog.Info("connecting to tunnel server", "url", cfg.ServerURL, "port", port)

	// Dial the WebSocket. The dialer respects ctx for the initial handshake.
	conn, _, err := websocket.DefaultDialer.DialContext(ctx, cfg.ServerURL, nil)
	if err != nil {
		return fmt.Errorf("dial: %w", err)
	}
	defer conn.Close()

	// Send registration message.
	regMsg := protocol.RegisterMessage{
		Type:  protocol.TypeRegister,
		Token: cfg.Token,
	}
	if err := conn.WriteJSON(regMsg); err != nil {
		return fmt.Errorf("send register: %w", err)
	}

	// Read the server's reply — it should be a RegisteredMessage.
	var raw json.RawMessage
	if err := conn.ReadJSON(&raw); err != nil {
		return fmt.Errorf("read registered: %w", err)
	}

	var envelope struct {
		Type protocol.MessageType `json:"type"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return fmt.Errorf("decode envelope: %w", err)
	}

	if envelope.Type == protocol.TypeError {
		var errMsg protocol.ErrorMessage
		_ = json.Unmarshal(raw, &errMsg)
		return fmt.Errorf("server rejected registration: %s", errMsg.Message)
	}

	if envelope.Type != protocol.TypeRegistered {
		return fmt.Errorf("unexpected message type %q after registration", envelope.Type)
	}

	var registered protocol.RegisteredMessage
	if err := json.Unmarshal(raw, &registered); err != nil {
		return fmt.Errorf("decode registered: %w", err)
	}

	// Derive the public URL from the server URL and the tunnel ID.
	// wss://example.com/tunnel/connect → https://abc123.example.com
	publicURL := buildPublicURL(cfg.ServerURL, registered.TunnelID)
	fmt.Printf("\n  Tunnel active: %s → localhost:%d\n\n", publicURL, port)
	slog.Info("tunnel established",
		"tunnel_id", registered.TunnelID,
		"public_url", publicURL,
		"local_port", port)

	// Reset backoff indicator — tell the inspector we're connected.
	inspector.SetTunnelURL(port, publicURL)

	// Create a forwarder that knows how to hit localhost:PORT.
	fwd := NewForwarder(port)

	// We'll dispatch each incoming request in its own goroutine so slow
	// local apps don't block other requests. We use a channel + goroutine
	// to send responses back, because conn.WriteJSON is not concurrency-safe.
	writeCh := make(chan protocol.ResponseMessage, 32)

	// Response writer goroutine — sole owner of conn for writes.
	go func() {
		for {
			select {
			case resp, ok := <-writeCh:
				if !ok {
					return
				}
				if err := conn.WriteJSON(resp); err != nil {
					slog.Error("failed to write response to server", "err", err)
					// Close the connection so the read loop detects the error.
					conn.Close()
					return
				}
			case <-ctx.Done():
				return
			}
		}
	}()

	// Main read loop — receive RequestMessages from the server.
	for {
		var rawMsg json.RawMessage
		if err := conn.ReadJSON(&rawMsg); err != nil {
			// Check if we're shutting down intentionally.
			select {
			case <-ctx.Done():
				return nil
			default:
			}
			return fmt.Errorf("read from server: %w", err)
		}

		var envelope struct {
			Type protocol.MessageType `json:"type"`
		}
		if err := json.Unmarshal(rawMsg, &envelope); err != nil {
			slog.Error("malformed message from server", "err", err)
			continue
		}

		if envelope.Type != protocol.TypeRequest {
			slog.Warn("unexpected message type from server", "type", envelope.Type)
			continue
		}

		var req protocol.RequestMessage
		if err := json.Unmarshal(rawMsg, &req); err != nil {
			slog.Error("failed to decode request message", "err", err)
			continue
		}

		// Record the request in the inspector.
		inspector.Record(req, port)

		// Forward the request in a goroutine so other requests can proceed
		// concurrently while this one is waiting for localhost.
		go func(r protocol.RequestMessage) {
			resp, err := fwd.Forward(ctx, r)
			if err != nil {
				slog.Error("forward error", "request_id", r.ID, "err", err)
				// Send a 500 so the browser gets something.
				resp = makeErrorResponse(r.ID, 500, fmt.Sprintf("forward error: %v", err))
			}
			// Update inspector with the response status.
			inspector.UpdateStatus(r.ID, resp.Status)
			// Put the response on the write channel.
			select {
			case writeCh <- resp:
			case <-ctx.Done():
			}
		}(req)
	}
}

// buildPublicURL converts the WebSocket server URL and a tunnel ID into the
// public HTTPS URL that browsers should hit.
//
// Examples:
//
//	wss://example.com/tunnel/connect + "abc123" → "https://abc123.example.com"
//	ws://localhost:8080/tunnel/connect + "abc123" → "http://abc123.localhost:8080"
func buildPublicURL(serverURL, tunnelID string) string {
	// Replace the ws/wss scheme with http/https.
	url := serverURL
	var scheme string
	switch {
	case len(url) > 6 && url[:6] == "wss://":
		scheme = "https://"
		url = url[6:]
	case len(url) > 5 && url[:5] == "ws://":
		scheme = "http://"
		url = url[5:]
	default:
		scheme = "https://"
	}

	// Remove the path part (/tunnel/connect).
	if idx := indexOf(url, "/"); idx != -1 {
		url = url[:idx]
	}

	return scheme + tunnelID + "." + url
}

// indexOf returns the index of the first occurrence of sep in s,
// or -1 if not present. Used to avoid importing strings just for this.
func indexOf(s, sep string) int {
	for i := 0; i <= len(s)-len(sep); i++ {
		if s[i:i+len(sep)] == sep {
			return i
		}
	}
	return -1
}
