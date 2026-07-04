// Command client is the local tunnel client. Run it on your laptop to expose
// a local HTTP server to the internet via the tunnel server.
//
// Usage:
//
//	./client --server wss://yourdomain.com/tunnel/connect --port 3000
//	./client --server wss://yourdomain.com/tunnel/connect --port 3000 --port 5432 --token secret
package main

import (
	"context"
	"flag"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/sabarinath/gotunnel/internal/client"
)

// multiFlag lets the --port flag be specified multiple times on the command
// line, e.g. --port 3000 --port 5432. It implements flag.Value so we can
// register it with the standard flag package.
type multiFlag []int

// String returns a human-readable representation, required by flag.Value.
func (m *multiFlag) String() string {
	if len(*m) == 0 {
		return "[]"
	}
	return "multiple ports"
}

// Set is called by the flag package each time --port appears. We parse the
// string into an int and append it to the slice.
func (m *multiFlag) Set(s string) error {
	var port int
	if _, err := parseIntFlag(s, &port); err != nil {
		return err
	}
	*m = append(*m, port)
	return nil
}

func main() {
	// --- Parse command-line flags ---
	serverURL := flag.String("server", "wss://localhost:8443/tunnel/connect",
		"WebSocket URL of the tunnel server")
	token := flag.String("token", "", "Auth token (must match TOKEN env var on the server)")

	var ports multiFlag
	flag.Var(&ports, "port", "Local port to tunnel (can be specified multiple times)")

	flag.Parse()

	// Default to port 3000 if none were specified.
	if len(ports) == 0 {
		ports = multiFlag{3000}
	}

	// --- Set up structured logging ---
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{
		Level: slog.LevelInfo,
	}))
	slog.SetDefault(logger)

	// --- Create the client ---
	cfg := client.Config{
		ServerURL: *serverURL,
		Token:     *token,
		Ports:     []int(ports),
	}
	c := client.NewClient(cfg)

	// --- Graceful shutdown ---
	// Ctrl+C or SIGTERM → cancel context → client closes WebSocket and exits.
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	slog.Info("starting gotunnel client",
		"server", *serverURL,
		"ports", []int(ports))

	if err := c.Run(ctx); err != nil {
		slog.Error("client exited with error", "err", err)
		os.Exit(1)
	}

	slog.Info("client stopped cleanly")
}

// parseIntFlag parses a decimal integer string into *out.
// Returns (n, nil) on success or (0, error) on failure.
func parseIntFlag(s string, out *int) (int, error) {
	n := 0
	for _, ch := range s {
		if ch < '0' || ch > '9' {
			return 0, flag.ErrHelp
		}
		n = n*10 + int(ch-'0')
	}
	*out = n
	return n, nil
}
