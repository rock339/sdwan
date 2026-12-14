// Package main 是区域中继（relay）的入口。
package main

import (
	"context"
	"crypto/tls"
	"errors"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"syscall"

	"sdwan/internal/version"

	"sdwan/internal/logging"
	"sdwan/internal/relay"
	"sdwan/internal/token"
)

func main() {
	for _, arg := range os.Args[1:] {
		if arg == "-version" {
			slog.Info("version", "build", version.String())
			return
		}
	}
	cfg, err := loadConfig(os.Args[1:])
	if err != nil {
		slog.Error("fatal", "err", err)
		os.Exit(1)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	logging.Setup(cfg.LogLevel)
	if err := run(ctx, cfg); err != nil && !errors.Is(err, context.Canceled) {
		slog.Error("fatal", "err", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, cfg Config) error {
	pub, err := os.ReadFile(cfg.TokenPub)
	if err != nil {
		return err
	}
	srv, err := relay.NewServer(relay.ServerConfig{RegionID: cfg.RegionID}, token.NewVerifier(pub))
	if err != nil {
		return err
	}

	ln, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		return err
	}
	if cfg.Cert != "" && cfg.Key != "" {
		cert, err := tls.LoadX509KeyPair(cfg.Cert, cfg.Key)
		if err != nil {
			return err
		}
		ln = tls.NewListener(ln, &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS13})
		slog.Info("relay listening", "addr", cfg.Listen, "tls", true, "region", cfg.RegionID)
	} else {
		slog.Info("relay listening", "addr", cfg.Listen, "tls", false, "region", cfg.RegionID)
	}
	return srv.Serve(ctx, ln)
}
