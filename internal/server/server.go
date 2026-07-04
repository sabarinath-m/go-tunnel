package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strings"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	"github.com/sabarinath/gotunnel/internal/protocol"
	"golang.org/x/crypto/acme/autocert"
)

// upgrader converts a plain HTTP connection into a WebSocket connection.
// CheckOrigin always returns true so clients can connect from any origin —
// this is intentional for a tunnel server.
var upgrader = websocket.Upgrader{
	CheckOrigin: func(r *http.Request) bool { return true },
}

// Config holds the runtime configuration for the tunnel server.
type Config struct {
	// Domain is the base domain, e.g. "example.com".
	// Tunnels get subdomains like "abc123.example.com".
	Domain string

	// CertDir is where Let's Encrypt certificates are cached on disk.
	// The autocert library writes files here so it doesn't re-request
	// a new certificate every time the server restarts.
	CertDir string

	// RequiredToken is the auth token clients must present.
	// If empty, auth is disabled and all clients are accepted.
	RequiredToken string

	// Port, when non-zero, runs a plain HTTP server on that port instead of
	// the production TLS setup on :80/:443. Use this for local development.
	Port int
}

// Server is the main tunnel server. It owns the registry and handles
// all incoming WebSocket and HTTP tunnel traffic.
type Server struct {
	config   Config
	registry *Registry
}

// New creates a Server with the given configuration.
func New(cfg Config) *Server {
	return &Server{
		config:   cfg,
		registry: NewRegistry(),
	}
}

// Run starts the server and blocks until the context is cancelled.
//
// If Config.Port is set, it runs a plain HTTP server on that port (dev mode).
// Otherwise it runs production mode: HTTPS on :443 with autocert TLS and an
// HTTP→HTTPS redirect on :80.
func (s *Server) Run(ctx context.Context) error {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", s.handleHealthz)
	mux.HandleFunc("/tunnel/connect", s.handleTunnelConnect)
	mux.HandleFunc("/", s.handleTunnelRequest)

	if s.config.Port != 0 {
		return s.runDev(ctx, mux)
	}
	return s.runProd(ctx, mux)
}

// runDev runs a plain HTTP server on the configured port. No TLS, no autocert.
func (s *Server) runDev(ctx context.Context, mux http.Handler) error {
	addr := fmt.Sprintf(":%d", s.config.Port)
	srv := &http.Server{Addr: addr, Handler: mux}

	errCh := make(chan error, 1)
	go func() {
		slog.Info("starting dev tunnel server (plain HTTP)", "addr", addr, "domain", s.config.Domain)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			errCh <- err
		}
	}()

	select {
	case <-ctx.Done():
		slog.Info("shutting down server")
		_ = srv.Shutdown(context.Background())
		return nil
	case err := <-errCh:
		return err
	}
}

// runProd runs the production setup: HTTPS on :443 with autocert and HTTP→HTTPS on :80.
func (s *Server) runProd(ctx context.Context, mux http.Handler) error {
	manager := &autocert.Manager{
		Prompt:     autocert.AcceptTOS,
		Cache:      autocert.DirCache(s.config.CertDir),
		HostPolicy: autocert.HostWhitelist(s.config.Domain),
	}

	httpsServer := &http.Server{
		Addr:      ":443",
		Handler:   mux,
		TLSConfig: manager.TLSConfig(),
	}
	httpServer := &http.Server{
		Addr:    ":80",
		Handler: manager.HTTPHandler(http.HandlerFunc(redirectToHTTPS)),
	}

	errCh := make(chan error, 2)

	go func() {
		slog.Info("starting HTTP redirect server", "addr", ":80")
		if err := httpServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			errCh <- err
		}
	}()

	go func() {
		slog.Info("starting HTTPS tunnel server", "addr", ":443", "domain", s.config.Domain)
		if err := httpsServer.ListenAndServeTLS("", ""); err != nil && err != http.ErrServerClosed {
			errCh <- err
		}
	}()

	select {
	case <-ctx.Done():
		slog.Info("shutting down server")
		_ = httpsServer.Shutdown(context.Background())
		_ = httpServer.Shutdown(context.Background())
		return nil
	case err := <-errCh:
		return err
	}
}

// handleHealthz responds with 200 OK and a short message.
// Used by monitoring tools to check that the server is alive.
func (s *Server) handleHealthz(w http.ResponseWriter, r *http.Request) {
	w.WriteHeader(http.StatusOK)
	if _, err := w.Write([]byte("ok")); err != nil {
		slog.Error("failed to write healthz response", "err", err)
	}
}

// handleTunnelConnect upgrades the HTTP connection to WebSocket and handles
// the lifecycle of one tunnel client:
//  1. Upgrade to WebSocket.
//  2. Read the first message, which must be a RegisterMessage.
//  3. Validate the auth token (if configured).
//  4. Assign a unique tunnel ID and register the client.
//  5. Send a RegisteredMessage back so the client knows its URL.
//  6. Loop: read response messages from the client and deliver them.
//  7. On disconnect, unregister the client.
func (s *Server) handleTunnelConnect(w http.ResponseWriter, r *http.Request) {
	// Upgrade the HTTP connection to WebSocket.
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		slog.Error("WebSocket upgrade failed", "err", err)
		return
	}
	defer conn.Close()

	// Read the first message — it must be a RegisterMessage.
	var rawMsg json.RawMessage
	if err := conn.ReadJSON(&rawMsg); err != nil {
		slog.Error("failed to read registration message", "err", err)
		return
	}

	var reg protocol.RegisterMessage
	if err := json.Unmarshal(rawMsg, &reg); err != nil || reg.Type != protocol.TypeRegister {
		slog.Error("first message was not a register message")
		writeWSError(conn, "first message must be of type 'register'")
		return
	}

	// Check auth token if the server requires one.
	requiredToken := os.Getenv("TOKEN")
	if requiredToken == "" {
		requiredToken = s.config.RequiredToken
	}
	if requiredToken != "" && reg.Token != requiredToken {
		slog.Warn("client sent wrong or missing auth token",
			"remote", r.RemoteAddr)
		writeWSError(conn, "invalid auth token")
		return
	}

	// Assign a unique tunnel ID (first 8 characters of a UUID, lowercase).
	// This gives us e.g. "3f2a1b4c" — short enough to type, unique enough
	// that collisions are extremely unlikely.
	tunnelID := strings.ReplaceAll(uuid.New().String(), "-", "")[:8]

	// Register the client.
	entry := s.registry.Register(tunnelID, conn)
	defer s.registry.Unregister(tunnelID)

	slog.Info("client connected", "tunnel_id", tunnelID, "remote", r.RemoteAddr)

	// Tell the client its tunnel ID.
	registered := protocol.RegisteredMessage{
		Type:     protocol.TypeRegistered,
		TunnelID: tunnelID,
	}
	if err := entry.writeMessage(registered); err != nil {
		slog.Error("failed to send registered message", "tunnel_id", tunnelID, "err", err)
		return
	}

	// Read loop: wait for ResponseMessages from the client.
	// Each response corresponds to an HTTP request we forwarded earlier.
	for {
		var raw json.RawMessage
		if err := conn.ReadJSON(&raw); err != nil {
			// Any read error means the connection is gone.
			if !websocket.IsCloseError(err, websocket.CloseNormalClosure, websocket.CloseGoingAway) {
				slog.Info("client disconnected", "tunnel_id", tunnelID, "err", err)
			}
			return
		}

		// Peek at the "type" field to decide how to decode the message.
		var envelope struct {
			Type protocol.MessageType `json:"type"`
		}
		if err := json.Unmarshal(raw, &envelope); err != nil {
			slog.Error("malformed message from client", "tunnel_id", tunnelID, "err", err)
			continue
		}

		switch envelope.Type {
		case protocol.TypeResponse:
			var resp protocol.ResponseMessage
			if err := json.Unmarshal(raw, &resp); err != nil {
				slog.Error("failed to decode response message", "tunnel_id", tunnelID, "err", err)
				continue
			}
			// Deliver the response to the waiting HTTP handler.
			if err := s.registry.DeliverResponse(resp); err != nil {
				// This is normal if the HTTP handler already timed out.
				slog.Info("late response (request timed out)", "request_id", resp.ID)
			}

		default:
			slog.Warn("unexpected message type from client",
				"tunnel_id", tunnelID, "type", envelope.Type)
		}
	}
}

// handleTunnelRequest is the catch-all handler for HTTP requests coming
// from the internet. It hands off to ProxyRequest which does the heavy
// lifting of forwarding the request to the right tunnel client.
func (s *Server) handleTunnelRequest(w http.ResponseWriter, r *http.Request) {
	// Skip requests to the server's own domain (no subdomain).
	host := r.Host
	if idx := strings.LastIndex(host, ":"); idx != -1 {
		host = host[:idx]
	}
	if host == s.config.Domain || !strings.Contains(host, ".") {
		http.Error(w, "no tunnel found", http.StatusNotFound)
		return
	}

	ProxyRequest(r.Context(), w, r, s.registry, nil)
}

// redirectToHTTPS handles plain HTTP requests by sending a 301 redirect
// to the same URL but with https:// instead of http://.
func redirectToHTTPS(w http.ResponseWriter, r *http.Request) {
	target := "https://" + r.Host + r.URL.RequestURI()
	http.Redirect(w, r, target, http.StatusMovedPermanently)
}

// writeWSError sends an ErrorMessage over the WebSocket connection
// and then closes it. Used when we need to reject a client cleanly.
func writeWSError(conn *websocket.Conn, msg string) {
	errMsg := protocol.ErrorMessage{
		Type:    protocol.TypeError,
		Message: msg,
	}
	// Best-effort write — if it fails we just close anyway.
	_ = conn.WriteJSON(errMsg)
}
