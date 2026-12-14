//go:build !android && !ios

// Package main 是节点守护进程（agent）的入口。
package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"sdwan/internal/version"

	"golang.org/x/crypto/curve25519"

	"sdwan/internal/agent"
	"sdwan/internal/control"
	"sdwan/internal/logging"
	"sdwan/internal/platform"
	"sdwan/internal/proto"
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
	machine, err := loadMachineKey(cfg.MachineKey)
	if err != nil {
		return err
	}
	nodeKey, err := loadNodeKey(cfg.NodeKey)
	if err != nil {
		return err
	}
	nodePub, err := curve25519.X25519(nodeKey[:], curve25519.Basepoint)
	if err != nil {
		return err
	}

	client, err := control.NewClientWithSigner(control.ClientConfig{
		URL:        cfg.ControlURL,
		Network:    cfg.Network,
		MachineKey: proto.MachineKey(machine.Public().(ed25519.PublicKey)),
		NodeKey:    proto.NodeKey(nodePub),
	}, machine)
	if err != nil {
		return err
	}

	a, err := agent.New(agent.Config{
		Name:          cfg.Tun,
		MTU:           cfg.MTU,
		Listen:        cfg.Listen,
		NodeKey:       proto.NodeKey(nodeKey),
		Relay:         &agent.RelayConfig{Region: uint32(cfg.RelayRegion)},
		DNSHostsFile:  cfg.DNSHosts,
		MetricsListen: cfg.MetricsListen,
	}, agent.Deps{
		Tun:     platform.NewTunProvider(),
		Routes:  platform.NewRouteManager(),
		Addr:    platform.NewAddrManager(),
		Control: client,
	})
	if err != nil {
		return err
	}

	slog.Info("agent starting", "tun", cfg.Tun, "control", cfg.ControlURL, "network", cfg.Network)
	return a.Run(ctx)
}

func loadMachineKey(path string) (ed25519.PrivateKey, error) {
	if raw, err := os.ReadFile(path); err == nil {
		switch len(raw) {
		case ed25519.SeedSize:
			return ed25519.NewKeyFromSeed(raw), nil
		case ed25519.PrivateKeySize:
			return ed25519.PrivateKey(raw), nil
		default:
			return nil, errors.New("invalid machine key file")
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
	slog.Info("machine key generated", "path", path)
	return priv, nil
}

func loadNodeKey(path string) ([32]byte, error) {
	var key [32]byte
	if raw, err := os.ReadFile(path); err == nil {
		if len(raw) != len(key) {
			return key, errors.New("invalid node key file")
		}
		copy(key[:], raw)
		return key, nil
	}
	if _, err := rand.Read(key[:]); err != nil {
		return key, err
	}
	if err := os.WriteFile(path, key[:], 0o600); err != nil {
		return key, err
	}
	slog.Info("node key generated", "path", path)
	return key, nil
}
