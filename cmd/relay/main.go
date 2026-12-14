// Package main 是区域中继（relay）的入口。
package main

import (
	"context"
	"crypto/tls"
	"errors"
	"log"
	"net"
	"os"
	"os/signal"
	"syscall"

	"sdwan/internal/version"

	"sdwan/internal/relay"
	"sdwan/internal/token"
)

func main() {
	for _, arg := range os.Args[1:] {
		if arg == "-version" {
			log.Print(version.String())
			return
		}
	}
	cfg, err := loadConfig(os.Args[1:])
	if err != nil {
		log.Fatal(err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, cfg); err != nil && !errors.Is(err, context.Canceled) {
		log.Fatal(err)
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
		log.Printf("relay listening on %s (TLS, region %d)", cfg.Listen, cfg.RegionID)
	} else {
		log.Printf("relay listening on %s (plain TCP, region %d)", cfg.Listen, cfg.RegionID)
	}
	return srv.Serve(ctx, ln)
}
