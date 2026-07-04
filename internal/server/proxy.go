package server

import (
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/sabarinath/gotunnel/internal/protocol"
)

// responseTimeout is how long we wait for the tunnel client to forward a
// request to localhost and send back a response before giving up.
const responseTimeout = 30 * time.Second

// ProxyRequest is the core of the tunnel server. It:
//  1. Extracts the tunnel ID from the request's Host header.
//  2. Looks up the connected client for that tunnel.
//  3. Packages the HTTP request into a JSON message and sends it to the client.
//  4. Waits for the client to send back a response (up to 30 seconds).
//  5. Writes that response back to the browser.
//
// If anything goes wrong (no such tunnel, client too slow, etc.) it writes
// an appropriate HTTP error to w.
func ProxyRequest(ctx context.Context, w http.ResponseWriter, r *http.Request, reg *Registry, inspector *Inspector) {
	// --- Step 1: Figure out which tunnel this request is for. ---
	// The Host header looks like "abc123.yourdomain.com" or "abc123.yourdomain.com:443".
	// We want just "abc123".
	tunnelID, err := extractTunnelID(r.Host)
	if err != nil {
		slog.Error("could not extract tunnel ID from Host header",
			"host", r.Host, "err", err)
		http.Error(w, "invalid tunnel URL", http.StatusBadRequest)
		return
	}

	// --- Step 2: Look up the tunnel client. ---
	entry, ok := reg.GetTunnel(tunnelID)
	if !ok {
		slog.Info("request for unknown tunnel", "tunnel_id", tunnelID)
		http.Error(w, fmt.Sprintf("tunnel %q not found or client is offline", tunnelID),
			http.StatusNotFound)
		return
	}

	// --- Step 3: Build the RequestMessage. ---
	requestID := uuid.New().String()

	// Read the full request body so we can base64-encode it.
	bodyBytes, err := io.ReadAll(r.Body)
	if err != nil {
		slog.Error("failed to read request body", "err", err)
		http.Error(w, "failed to read request body", http.StatusInternalServerError)
		return
	}

	// Flatten the headers map: http.Header maps a name to a slice of values
	// (because a header can appear multiple times). We join multiple values
	// with a comma, which is valid per RFC 7230.
	flatHeaders := make(map[string]string, len(r.Header))
	for name, values := range r.Header {
		flatHeaders[name] = strings.Join(values, ", ")
	}

	msg := protocol.RequestMessage{
		Type:    protocol.TypeRequest,
		ID:      requestID,
		Method:  r.Method,
		Path:    r.URL.RequestURI(), // includes path + query string
		Headers: flatHeaders,
		Body:    base64.StdEncoding.EncodeToString(bodyBytes),
	}

	// --- Step 4: Register a response channel BEFORE sending the message. ---
	// We do this before the send so we can't miss a very fast response.
	respCh := make(chan protocol.ResponseMessage, 1)
	reg.AddPending(requestID, respCh)
	defer reg.RemovePending(requestID)

	// Track request in the inspector (status -1 = in progress).
	startTime := time.Now()
	if inspector != nil {
		inspector.Add(protocol.InspectorEntry{
			ID:        requestID,
			Method:    r.Method,
			Path:      r.URL.RequestURI(),
			Status:    -1,
			StartedAt: startTime.UnixMilli(),
		})
	}

	// Send the request to the client over WebSocket.
	if err := entry.writeMessage(msg); err != nil {
		slog.Error("failed to send request to client",
			"tunnel_id", tunnelID, "request_id", requestID, "err", err)
		http.Error(w, "tunnel client unreachable", http.StatusBadGateway)
		return
	}

	slog.Info("forwarded request to client",
		"tunnel_id", tunnelID, "request_id", requestID,
		"method", r.Method, "path", r.URL.RequestURI())

	// --- Step 5: Wait for the response or time out. ---
	// We create a child context with a 30-second deadline. If the client
	// doesn't respond in time, the select will hit the ctx.Done() case.
	timeoutCtx, cancel := context.WithTimeout(ctx, responseTimeout)
	defer cancel()

	select {
	case resp := <-respCh:
		// The client sent back a response. Write it to the browser.
		durationMs := time.Since(startTime).Milliseconds()
		slog.Info("received response from client",
			"tunnel_id", tunnelID, "request_id", requestID,
			"status", resp.Status, "duration_ms", durationMs)

		// Update inspector entry with final status and duration.
		if inspector != nil {
			inspector.Update(requestID, resp.Status, durationMs)
		}

		writeProxiedResponse(w, resp)

	case <-timeoutCtx.Done():
		slog.Error("timeout waiting for client response",
			"tunnel_id", tunnelID, "request_id", requestID)
		if inspector != nil {
			inspector.Update(requestID, 504, time.Since(startTime).Milliseconds())
		}
		http.Error(w, "tunnel client did not respond in time", http.StatusGatewayTimeout)
	}
}

// extractTunnelID parses the Host header and returns the subdomain part.
// For example "abc123.example.com" → "abc123".
// Returns an error if the host doesn't contain a dot.
func extractTunnelID(host string) (string, error) {
	// Strip the port if present (e.g. "abc123.example.com:443" → "abc123.example.com").
	if idx := strings.LastIndex(host, ":"); idx != -1 {
		host = host[:idx]
	}

	parts := strings.SplitN(host, ".", 2)
	if len(parts) < 2 {
		return "", fmt.Errorf("host %q has no subdomain", host)
	}
	tunnelID := parts[0]
	if tunnelID == "" {
		return "", fmt.Errorf("empty subdomain in host %q", host)
	}
	return tunnelID, nil
}

// writeProxiedResponse copies a ResponseMessage back to the browser's
// http.ResponseWriter. It sets the headers, status code, and body.
func writeProxiedResponse(w http.ResponseWriter, resp protocol.ResponseMessage) {
	// Copy response headers from the client to the browser response.
	for name, value := range resp.Headers {
		// Skip headers that http.ResponseWriter manages automatically.
		if strings.EqualFold(name, "Transfer-Encoding") {
			continue
		}
		w.Header().Set(name, value)
	}

	// Write the status code.
	w.WriteHeader(resp.Status)

	// Decode the base64 body and write it.
	if resp.Body != "" {
		bodyBytes, err := base64.StdEncoding.DecodeString(resp.Body)
		if err != nil {
			slog.Error("failed to decode response body from client", "err", err)
			return
		}
		if _, err := w.Write(bodyBytes); err != nil {
			slog.Error("failed to write response body to browser", "err", err)
		}
	}
}
