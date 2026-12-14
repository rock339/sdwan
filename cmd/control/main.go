//go:build !mips && !mipsle && !mips64 && !mips64le

// Package main 是控制面协调器（control）的入口。
package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"

	"sdwan/internal/version"

	"sdwan/internal/control"
	"sdwan/internal/logging"
	"sdwan/internal/store"
	"sdwan/internal/store/sqlite"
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
	logging.Setup(cfg.LogLevel)
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, cfg); err != nil && !errors.Is(err, context.Canceled) {
		slog.Error("fatal", "err", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, cfg Config) error {
	st, err := sqlite.Open("sqlite://" + cfg.Storage)
	if err != nil {
		return err
	}
	defer func() { _ = st.Close() }()

	// 首次启动自举一个默认网络（ID=1），便于 demo 与 CLI 直接可用。
	if _, err := st.Network(ctx, 1); err != nil {
		if err := st.UpsertNetwork(ctx, store.Network{
			ID: 1, Name: "default", DHCPv4: "10.0.0.0/24", DHCPv6: "fd00::/64",
		}); err != nil {
			return err
		}
		slog.Info("network bootstrapped", "net", 1)
	}

	priv, err := loadSignerKey(cfg.TokenKey)
	if err != nil {
		return err
	}
	policy := control.NewPolicyStore()
	srv, err := control.NewServer(control.ServerDeps{Store: st, Signer: token.NewSigner(priv), Policy: policy})
	if err != nil {
		return err
	}

	if cfg.AdminListen != "" {
		if cfg.AdminToken != "" {
			slog.Info("admin auth enabled")
		}
		go func() {
			slog.Info("admin rest listening", "addr", cfg.AdminListen)
			if err := http.ListenAndServe(cfg.AdminListen, control.NewAdminHandler(st, policy, cfg.WebRoot, cfg.AdminToken)); err != nil {
				slog.Warn("admin rest stopped", "err", err)
			}
		}()
	}

	ln, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		return err
	}
	slog.Info("control listening", "addr", cfg.Listen)
	return srv.Serve(ctx, ln)
}

// loadSignerKey 读取或生成 Ed25519 令牌签名密钥，并把公钥写到 <path>.pub。
func loadSignerKey(path string) (ed25519.PrivateKey, error) {
	if raw, err := os.ReadFile(path); err == nil {
		switch len(raw) {
		case ed25519.SeedSize:
			return ed25519.NewKeyFromSeed(raw), nil
		case ed25519.PrivateKeySize:
			return ed25519.PrivateKey(raw), nil
		default:
			return nil, fmt.Errorf("invalid key file %s", path)
		}
	}

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(path, priv.Seed(), 0o600); err != nil {
		return nil, err
	}
	if err := os.WriteFile(path+".pub", pub, 0o644); err != nil {
		return nil, err
	}
	slog.Info("token key generated", "path", path, "pub", path+".pub")
	return priv, nil
}
