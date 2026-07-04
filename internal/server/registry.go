// Package server contains the tunnel server logic: accepting WebSocket
// connections from clients, routing incoming HTTP requests to the right
// client, and collecting responses.
package server

import (
	"fmt"
	"sync"

	"github.com/gorilla/websocket"
	"github.com/sabarinath/gotunnel/internal/protocol"
)

// tunnelEntry holds everything the server needs to know about one connected
// tunnel client: its WebSocket connection, its assigned ID, and a mutex to
// make sure only one goroutine writes to the socket at a time.
type tunnelEntry struct {
	// conn is the WebSocket connection to the client.
	conn *websocket.Conn

	// tunnelID is the subdomain prefix assigned to this client,
	// e.g. "abc123" → "abc123.yourdomain.com".
	tunnelID string

	// mu protects writes to conn. WebSocket connections are not safe for
	// concurrent writes, so we serialize them with this mutex.
	mu sync.Mutex
}

// writeMessage safely encodes msg as JSON and sends it over the WebSocket.
// The mutex ensures that if two goroutines try to write at the same time,
// they take turns rather than corrupting the stream.
func (t *tunnelEntry) writeMessage(msg any) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.conn.WriteJSON(msg)
}

// Registry keeps track of all currently connected tunnel clients and the
// in-flight HTTP requests waiting for a response from those clients.
//
// sync.Map is used for both maps because multiple goroutines will read and
// write them concurrently. It handles the locking internally.
type Registry struct {
	// tunnels maps tunnelID (string) → *tunnelEntry.
	// When a client connects we add it; when it disconnects we remove it.
	tunnels sync.Map

	// pending maps requestID (string) → chan protocol.ResponseMessage.
	// When the server forwards a request to a client it creates a channel
	// here. When the client responds, a goroutine delivers the response
	// to that channel so the waiting HTTP handler can send it to the browser.
	pending sync.Map
}

// NewRegistry creates an empty Registry ready to accept clients.
func NewRegistry() *Registry {
	return &Registry{}
}

// Register stores a new client connection in the registry.
// It returns the assigned tunnelID so the caller can log it or send it
// back to the client in a RegisteredMessage.
func (r *Registry) Register(tunnelID string, conn *websocket.Conn) *tunnelEntry {
	entry := &tunnelEntry{
		conn:     conn,
		tunnelID: tunnelID,
	}
	r.tunnels.Store(tunnelID, entry)
	return entry
}

// Unregister removes a client from the registry when it disconnects.
// Safe to call multiple times — a second call is a no-op.
func (r *Registry) Unregister(tunnelID string) {
	r.tunnels.Delete(tunnelID)
}

// GetTunnel looks up a connected client by its tunnelID.
// Returns (entry, true) if the client is connected, or (nil, false) if not.
func (r *Registry) GetTunnel(tunnelID string) (*tunnelEntry, bool) {
	val, ok := r.tunnels.Load(tunnelID)
	if !ok {
		return nil, false
	}
	entry, ok := val.(*tunnelEntry)
	return entry, ok
}

// AddPending registers a channel that will receive the response for a given
// request ID. The proxy calls this before sending the RequestMessage to the
// client, so the channel is ready before any response could arrive.
func (r *Registry) AddPending(requestID string, ch chan protocol.ResponseMessage) {
	r.pending.Store(requestID, ch)
}

// RemovePending deletes the channel for a request ID. The proxy calls this
// after the response arrives (or after the timeout), to avoid leaking memory.
func (r *Registry) RemovePending(requestID string) {
	r.pending.Delete(requestID)
}

// DeliverResponse finds the channel waiting for a response with the given ID
// and sends the response to it. This is called by the goroutine that reads
// messages from the client WebSocket.
//
// Returns an error if no pending request with that ID was found, which
// would mean the response arrived after the timeout already cleaned things up.
func (r *Registry) DeliverResponse(resp protocol.ResponseMessage) error {
	val, ok := r.pending.Load(resp.ID)
	if !ok {
		return fmt.Errorf("no pending request for ID %s", resp.ID)
	}
	ch, ok := val.(chan protocol.ResponseMessage)
	if !ok {
		return fmt.Errorf("pending entry for ID %s has wrong type", resp.ID)
	}
	// Non-blocking send: if nobody is reading the channel (e.g. the HTTP
	// handler already timed out and moved on) we drop the response rather
	// than blocking forever.
	select {
	case ch <- resp:
	default:
	}
	return nil
}
