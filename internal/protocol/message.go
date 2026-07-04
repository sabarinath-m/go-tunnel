// Package protocol defines the message types that the server and client
// exchange over their WebSocket connection. Think of this as the "language"
// they speak to each other.
package protocol

// MessageType is a string tag we put on every message so the receiver knows
// what kind of message it's looking at before reading the rest of the fields.
type MessageType string

const (
	// TypeRegister is sent by the client right after it connects.
	// It tells the server "I'm here and ready to receive traffic."
	TypeRegister MessageType = "register"

	// TypeRegistered is sent by the server back to the client to confirm
	// registration and tell the client its assigned tunnel ID (subdomain).
	TypeRegistered MessageType = "registered"

	// TypeRequest is sent by the server to the client when a browser
	// sends an HTTP request through the tunnel.
	TypeRequest MessageType = "request"

	// TypeResponse is sent by the client back to the server after it has
	// forwarded the request to the local app and got a response.
	TypeResponse MessageType = "response"

	// TypeError is sent when something goes wrong and we want to inform
	// the other side.
	TypeError MessageType = "error"
)

// RegisterMessage is the first message the client sends after connecting.
// It may optionally include an auth token that the server will validate.
type RegisterMessage struct {
	// Type must always be TypeRegister.
	Type MessageType `json:"type"`

	// Token is the optional authentication token. If the server requires
	// auth, connections without the correct token are rejected.
	Token string `json:"token,omitempty"`
}

// RegisteredMessage is the server's reply to a RegisterMessage.
// It tells the client what subdomain it was assigned.
type RegisteredMessage struct {
	// Type must always be TypeRegistered.
	Type MessageType `json:"type"`

	// TunnelID is the unique ID assigned to this client's tunnel,
	// e.g. "abc123". The full URL will be "https://abc123.yourdomain.com".
	TunnelID string `json:"tunnel_id"`
}

// RequestMessage is sent from the server to the client when a browser
// makes an HTTP request to the tunnel URL. The client should forward
// this to localhost and return a ResponseMessage.
type RequestMessage struct {
	// Type must always be TypeRequest.
	Type MessageType `json:"type"`

	// ID is a unique identifier for this request. The client must include
	// the same ID in its ResponseMessage so the server can match them up.
	ID string `json:"id"`

	// Method is the HTTP method, e.g. "GET", "POST", "DELETE".
	Method string `json:"method"`

	// Path is the URL path and query string, e.g. "/api/hello?foo=bar".
	Path string `json:"path"`

	// Headers is a map of HTTP headers from the original browser request.
	// Keys are header names, values are the header values.
	Headers map[string]string `json:"headers"`

	// Body is the request body encoded as a base64 string.
	// We use base64 because JSON can't carry arbitrary binary data directly.
	// An empty body is an empty string "".
	Body string `json:"body"`
}

// ResponseMessage is sent from the client back to the server after the
// client has forwarded a RequestMessage to localhost and received a reply.
type ResponseMessage struct {
	// Type must always be TypeResponse.
	Type MessageType `json:"type"`

	// ID must match the ID from the corresponding RequestMessage.
	// The server uses this to find the waiting HTTP handler and deliver
	// the response to the browser.
	ID string `json:"id"`

	// Status is the HTTP status code returned by the local app,
	// e.g. 200, 404, 500.
	Status int `json:"status"`

	// Headers is a map of HTTP response headers from the local app.
	Headers map[string]string `json:"headers"`

	// Body is the response body encoded as a base64 string.
	Body string `json:"body"`
}

// ErrorMessage is sent when an error occurs that the other side should know
// about, for example when the server can't find a tunnel for a request.
type ErrorMessage struct {
	// Type must always be TypeError.
	Type MessageType `json:"type"`

	// Message is a human-readable description of the error.
	Message string `json:"message"`
}

// InspectorEntry is a record of a single tunneled request that gets shown
// on the request inspector dashboard at localhost:4040.
type InspectorEntry struct {
	// ID matches the RequestMessage.ID so we can update the entry
	// once we have the response status.
	ID string `json:"id"`

	// Method is the HTTP method, e.g. "GET".
	Method string `json:"method"`

	// Path is the URL path, e.g. "/api/hello".
	Path string `json:"path"`

	// Status is the HTTP status code from the local app response.
	// -1 means we're still waiting for the response.
	Status int `json:"status"`

	// DurationMs is how long (in milliseconds) the round trip took,
	// from when the server sent the request to when the client responded.
	DurationMs int64 `json:"duration_ms"`

	// StartedAt is when the request arrived, in Unix milliseconds.
	StartedAt int64 `json:"started_at"`
}
