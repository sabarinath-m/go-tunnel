package server_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/sabarinath/gotunnel/internal/protocol"
	"github.com/sabarinath/gotunnel/internal/server"
)

// TestExtractTunnelIDViaProxy tests that a request for an unknown tunnel
// returns 404. We use an httptest.Server with a real WebSocket upgrade path
// so we can also test the WebSocket registration flow.
func TestRegistryBasicOps(t *testing.T) {
	reg := server.NewRegistry()

	// Create a fake WebSocket connection using a test server.
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			t.Errorf("upgrade: %v", err)
			return
		}
		defer conn.Close()

		// Register, then wait a moment so the test can query the registry.
		reg.Register("test01", conn)
		time.Sleep(100 * time.Millisecond)
		reg.Unregister("test01")
	}))
	defer ts.Close()

	// Connect to the test server.
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http")
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()

	// Give the handler goroutine a moment to register.
	time.Sleep(50 * time.Millisecond)

	entry, ok := reg.GetTunnel("test01")
	if !ok {
		t.Fatal("expected test01 to be registered")
	}
	if entry == nil {
		t.Fatal("expected non-nil entry")
	}

	// Wait for the handler to unregister.
	time.Sleep(200 * time.Millisecond)
	_, ok = reg.GetTunnel("test01")
	if ok {
		t.Fatal("expected test01 to be unregistered after disconnect")
	}
}

// TestDeliverResponseToWaiter checks that DeliverResponse sends the
// response to the channel registered via AddPending.
func TestDeliverResponseToWaiter(t *testing.T) {
	reg := server.NewRegistry()

	ch := make(chan protocol.ResponseMessage, 1)
	reg.AddPending("req-abc", ch)
	defer reg.RemovePending("req-abc")

	resp := protocol.ResponseMessage{
		Type:   protocol.TypeResponse,
		ID:     "req-abc",
		Status: 200,
	}

	if err := reg.DeliverResponse(resp); err != nil {
		t.Fatalf("DeliverResponse failed: %v", err)
	}

	select {
	case got := <-ch:
		if got.Status != 200 {
			t.Errorf("status: got %d, want 200", got.Status)
		}
	case <-time.After(time.Second):
		t.Fatal("timeout waiting for response on channel")
	}
}

// TestDeliverResponseUnknownID checks that DeliverResponse returns an error
// when called with an ID that has no registered channel.
func TestDeliverResponseUnknownID(t *testing.T) {
	reg := server.NewRegistry()
	resp := protocol.ResponseMessage{ID: "no-such-id"}
	err := reg.DeliverResponse(resp)
	if err == nil {
		t.Fatal("expected error for unknown request ID, got nil")
	}
}

// TestInspectorAddAndUpdate tests the Inspector's in-memory record keeping.
func TestInspectorAddAndUpdate(t *testing.T) {
	ins := server.NewInspector()

	ins.Add(protocol.InspectorEntry{
		ID:     "e1",
		Method: "GET",
		Path:   "/hello",
		Status: -1,
	})

	entries := ins.Entries()
	if len(entries) != 1 {
		t.Fatalf("expected 1 entry, got %d", len(entries))
	}
	if entries[0].Status != -1 {
		t.Errorf("expected status -1, got %d", entries[0].Status)
	}

	ins.Update("e1", 200, 42)

	entries = ins.Entries()
	if entries[0].Status != 200 {
		t.Errorf("after update: expected status 200, got %d", entries[0].Status)
	}
	if entries[0].DurationMs != 42 {
		t.Errorf("after update: expected duration 42ms, got %d", entries[0].DurationMs)
	}
}
