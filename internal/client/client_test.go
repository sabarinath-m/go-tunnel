package client_test

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/sabarinath/gotunnel/internal/client"
	"github.com/sabarinath/gotunnel/internal/protocol"
)

// TestForwarderGET starts a real local HTTP server and verifies that
// the Forwarder correctly sends a GET request and captures the response.
func TestForwarderGET(t *testing.T) {
	// Start a tiny local HTTP server that returns "hello world".
	local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Test", "yes")
		w.WriteHeader(200)
		_, _ = w.Write([]byte("hello world"))
	}))
	defer local.Close()

	// The test server listens on a random port; extract it.
	port := localPort(t, local.URL)
	fwd := client.NewForwarder(port)

	req := protocol.RequestMessage{
		Type:   protocol.TypeRequest,
		ID:     "test-get",
		Method: "GET",
		Path:   "/",
	}

	resp, err := fwd.Forward(context.Background(), req)
	if err != nil {
		t.Fatalf("Forward returned error: %v", err)
	}

	if resp.Status != 200 {
		t.Errorf("status: got %d, want 200", resp.Status)
	}

	bodyBytes, err := base64.StdEncoding.DecodeString(resp.Body)
	if err != nil {
		t.Fatalf("base64 decode body: %v", err)
	}
	if string(bodyBytes) != "hello world" {
		t.Errorf("body: got %q, want %q", string(bodyBytes), "hello world")
	}
}

// TestForwarderUnreachable checks that when localhost refuses the connection
// we get a 502 (Bad Gateway) response rather than an error.
func TestForwarderUnreachable(t *testing.T) {
	// Port 1 is reserved and will always refuse connections.
	fwd := client.NewForwarder(1)
	req := protocol.RequestMessage{
		Type:   protocol.TypeRequest,
		ID:     "test-unreachable",
		Method: "GET",
		Path:   "/",
	}

	resp, err := fwd.Forward(context.Background(), req)
	if err != nil {
		t.Fatalf("expected no error (should return 502 response), got: %v", err)
	}
	if resp.Status != http.StatusBadGateway {
		t.Errorf("status: got %d, want %d", resp.Status, http.StatusBadGateway)
	}
}

// TestBuildPublicURL verifies the URL construction helper through the
// exported client package (tested indirectly via the Forwarder integration test).
// Here we just test the forwarder with a POST body.
func TestForwarderPOST(t *testing.T) {
	var receivedBody string
	local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		buf := make([]byte, 1024)
		n, _ := r.Body.Read(buf)
		receivedBody = string(buf[:n])
		w.WriteHeader(201)
	}))
	defer local.Close()

	port := localPort(t, local.URL)
	fwd := client.NewForwarder(port)

	body := base64.StdEncoding.EncodeToString([]byte(`{"name":"gopher"}`))
	req := protocol.RequestMessage{
		Type:   protocol.TypeRequest,
		ID:     "test-post",
		Method: "POST",
		Path:   "/items",
		Headers: map[string]string{
			"Content-Type": "application/json",
		},
		Body: body,
	}

	resp, err := fwd.Forward(context.Background(), req)
	if err != nil {
		t.Fatalf("Forward returned error: %v", err)
	}
	if resp.Status != 201 {
		t.Errorf("status: got %d, want 201", resp.Status)
	}
	if receivedBody != `{"name":"gopher"}` {
		t.Errorf("server received body %q, want %q", receivedBody, `{"name":"gopher"}`)
	}
}

// localPort extracts the integer port number from a URL like "http://127.0.0.1:PORT".
func localPort(t *testing.T, rawURL string) int {
	t.Helper()
	var port int
	// rawURL looks like "http://127.0.0.1:12345"
	_, err := fmt.Sscanf(rawURL, "http://127.0.0.1:%d", &port)
	if err != nil {
		t.Fatalf("could not parse port from %q: %v", rawURL, err)
	}
	return port
}

