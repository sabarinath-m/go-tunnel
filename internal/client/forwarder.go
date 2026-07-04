// Package client contains the logic for the tunnel client:
// connecting to the server, forwarding requests to localhost,
// and managing reconnections.
package client

import (
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/sabarinath/gotunnel/internal/protocol"
)

// Forwarder makes real HTTP requests to the local app (e.g. localhost:3000)
// on behalf of the tunnel server. It receives a RequestMessage, fires the
// equivalent HTTP request, and returns a ResponseMessage ready to send back.
type Forwarder struct {
	// localBaseURL is the URL prefix for the local app,
	// e.g. "http://localhost:3000".
	localBaseURL string

	// httpClient is the HTTP client used to make requests to localhost.
	// We keep one instance so Go can reuse TCP connections (keep-alive).
	httpClient *http.Client
}

// NewForwarder creates a Forwarder that will hit the given local port.
// port is an integer like 3000 and we build the base URL from it.
func NewForwarder(port int) *Forwarder {
	return &Forwarder{
		localBaseURL: fmt.Sprintf("http://localhost:%d", port),
		httpClient:   &http.Client{},
	}
}

// Forward takes a RequestMessage from the tunnel server, replays it as a
// real HTTP request against the local app, and returns the response as a
// ResponseMessage so the client can send it back over the WebSocket.
//
// ctx carries the timeout / cancellation from the caller. If the local app
// doesn't respond before the context deadline, we return a 502 response.
func (f *Forwarder) Forward(ctx context.Context, req protocol.RequestMessage) (protocol.ResponseMessage, error) {
	// --- Decode the request body from base64 ---
	// The server sent the body as a base64 string because JSON can't carry
	// raw binary data safely.
	var bodyReader io.Reader
	if req.Body != "" {
		bodyBytes, err := base64.StdEncoding.DecodeString(req.Body)
		if err != nil {
			return protocol.ResponseMessage{}, fmt.Errorf("decode request body: %w", err)
		}
		bodyReader = strings.NewReader(string(bodyBytes))
	}

	// --- Build the HTTP request ---
	// We target localhost, not the public URL. The path comes from the
	// RequestMessage, e.g. "/api/hello?foo=bar".
	url := f.localBaseURL + req.Path
	httpReq, err := http.NewRequestWithContext(ctx, req.Method, url, bodyReader)
	if err != nil {
		return protocol.ResponseMessage{}, fmt.Errorf("create request: %w", err)
	}

	// Copy the headers from the tunnel request to our local request.
	// This preserves things like Content-Type, Authorization, etc.
	for name, value := range req.Headers {
		// Skip the Host header — we want localhost's host, not the tunnel host.
		if strings.EqualFold(name, "Host") {
			continue
		}
		httpReq.Header.Set(name, value)
	}

	// --- Fire the request ---
	resp, err := f.httpClient.Do(httpReq)
	if err != nil {
		// The local app is down or refused the connection.
		// Return a 502 Bad Gateway so the browser gets a meaningful error.
		return makeErrorResponse(req.ID, http.StatusBadGateway,
			fmt.Sprintf("local app unreachable: %v", err)), nil
	}
	defer resp.Body.Close()

	// --- Read and encode the response body ---
	respBodyBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		return protocol.ResponseMessage{}, fmt.Errorf("read response body: %w", err)
	}

	// Flatten response headers (same logic as on the server side).
	flatHeaders := make(map[string]string, len(resp.Header))
	for name, values := range resp.Header {
		flatHeaders[name] = strings.Join(values, ", ")
	}

	return protocol.ResponseMessage{
		Type:    protocol.TypeResponse,
		ID:      req.ID,
		Status:  resp.StatusCode,
		Headers: flatHeaders,
		Body:    base64.StdEncoding.EncodeToString(respBodyBytes),
	}, nil
}

// makeErrorResponse builds a ResponseMessage that represents an error
// that occurred while trying to forward to localhost. The browser will
// see this as a normal HTTP error response.
func makeErrorResponse(requestID string, status int, msg string) protocol.ResponseMessage {
	return protocol.ResponseMessage{
		Type:    protocol.TypeResponse,
		ID:      requestID,
		Status:  status,
		Headers: map[string]string{"Content-Type": "text/plain"},
		Body:    base64.StdEncoding.EncodeToString([]byte(msg)),
	}
}
