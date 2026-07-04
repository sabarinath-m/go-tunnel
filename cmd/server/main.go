// Command server is the public-facing tunnel server. Run it on a VPS that
// has a wildcard DNS record pointing to it (*.yourdomain.com → VPS IP).
//
// Usage:
//
//	./server --domain yourdomain.com --cert-dir /var/cache/certs
//	TOKEN=secret ./server --domain yourdomain.com  (enable auth)
package main

import (
	"context"
	"flag"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/sabarinath/gotunnel/internal/server"
)

func main() {
	// --- Parse command-line flags ---
	domain := flag.String("domain", "localhost", "Base domain, e.g. example.com")
	certDir := flag.String("cert-dir", "/tmp/gotunnel-certs", "Directory to cache TLS certificates")
	port := flag.Int("port", 0, "Plain HTTP port for local dev (skips TLS). E.g. --port 8080")
	flag.Parse()

	if *domain == "" && *port == 0 {
		slog.Error("--domain or --port is required")
		os.Exit(1)
	}

	// --- Set up structured logging ---
	// slog.TextHandler writes key=value pairs to stderr, great for terminals.
	// In production you might swap this for slog.NewJSONHandler to send to a
	// log aggregator.
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{
		Level: slog.LevelInfo,
	}))
	slog.SetDefault(logger)

	// --- Create the server ---
	cfg := server.Config{
		Domain:  *domain,
		CertDir: *certDir,
		Port:    *port,
		// RequiredToken can be set via the TOKEN environment variable.
		// If TOKEN is set, clients must pass --token=<value> to connect.
		RequiredToken: os.Getenv("TOKEN"),
	}
	srv := server.New(cfg)

	// --- Graceful shutdown ---
	// Listen for Ctrl+C (SIGINT) or process manager signals (SIGTERM).
	// When we receive one we cancel the context, which tells the server to
	// stop accepting new connections and close existing ones cleanly.
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	slog.Info("starting gotunnel server", "domain", *domain)

	// Run blocks until ctx is cancelled or a fatal error occurs.
	if err := srv.Run(ctx); err != nil {
		slog.Error("server exited with error", "err", err)
		os.Exit(1)
	}

	slog.Info("server stopped cleanly")
}
