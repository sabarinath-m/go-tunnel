package protocol_test

import (
	"encoding/json"
	"testing"

	"github.com/sabarinath/gotunnel/internal/protocol"
)

// TestRequestMessageRoundTrip verifies that a RequestMessage can be
// marshalled to JSON and then unmarshalled back without losing any data.
// This is important because these messages cross the WebSocket wire.
func TestRequestMessageRoundTrip(t *testing.T) {
	original := protocol.RequestMessage{
		Type:   protocol.TypeRequest,
		ID:     "req-001",
		Method: "POST",
		Path:   "/api/echo",
		Headers: map[string]string{
			"Content-Type": "application/json",
		},
		Body: "aGVsbG8=", // base64 for "hello"
	}

	// Marshal to JSON bytes.
	data, err := json.Marshal(original)
	if err != nil {
		t.Fatalf("marshal failed: %v", err)
	}

	// Unmarshal back into a new struct.
	var decoded protocol.RequestMessage
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("unmarshal failed: %v", err)
	}

	// Check each field matches.
	if decoded.Type != original.Type {
		t.Errorf("Type: got %q, want %q", decoded.Type, original.Type)
	}
	if decoded.ID != original.ID {
		t.Errorf("ID: got %q, want %q", decoded.ID, original.ID)
	}
	if decoded.Method != original.Method {
		t.Errorf("Method: got %q, want %q", decoded.Method, original.Method)
	}
	if decoded.Path != original.Path {
		t.Errorf("Path: got %q, want %q", decoded.Path, original.Path)
	}
	if decoded.Body != original.Body {
		t.Errorf("Body: got %q, want %q", decoded.Body, original.Body)
	}
	if decoded.Headers["Content-Type"] != original.Headers["Content-Type"] {
		t.Errorf("Headers[Content-Type]: got %q, want %q",
			decoded.Headers["Content-Type"], original.Headers["Content-Type"])
	}
}

// TestResponseMessageRoundTrip verifies ResponseMessage serialises correctly.
func TestResponseMessageRoundTrip(t *testing.T) {
	original := protocol.ResponseMessage{
		Type:   protocol.TypeResponse,
		ID:     "req-001",
		Status: 200,
		Headers: map[string]string{
			"Content-Type": "application/json",
		},
		Body: "e30K", // base64 for "{}\n"
	}

	data, err := json.Marshal(original)
	if err != nil {
		t.Fatalf("marshal failed: %v", err)
	}

	var decoded protocol.ResponseMessage
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("unmarshal failed: %v", err)
	}

	if decoded.Status != original.Status {
		t.Errorf("Status: got %d, want %d", decoded.Status, original.Status)
	}
	if decoded.ID != original.ID {
		t.Errorf("ID: got %q, want %q", decoded.ID, original.ID)
	}
}

// TestRegisterMessageOmitsEmptyToken checks that the "token" field is
// omitted from JSON when it's empty, keeping wire messages clean.
func TestRegisterMessageOmitsEmptyToken(t *testing.T) {
	msg := protocol.RegisterMessage{Type: protocol.TypeRegister}
	data, err := json.Marshal(msg)
	if err != nil {
		t.Fatalf("marshal failed: %v", err)
	}

	// The JSON should NOT contain "token" when it's an empty string.
	jsonStr := string(data)
	if contains(jsonStr, `"token"`) {
		t.Errorf("expected token field to be omitted, but got: %s", jsonStr)
	}
}

// contains is a simple substring check helper to avoid importing strings.
func contains(s, substr string) bool {
	return len(s) >= len(substr) && (s == substr ||
		len(s) > 0 && containsHelper(s, substr))
}

func containsHelper(s, substr string) bool {
	for i := range s {
		if i+len(substr) <= len(s) && s[i:i+len(substr)] == substr {
			return true
		}
	}
	return false
}
