//go:build !mips && !mipsle && !mips64 && !mips64le

// Package main 是控制面协调器（control）的入口。
// 单二进制同时提供：控制通道（WebSocket）、管理 REST/API v1、内嵌 Web 控制台、SQLite 持久化。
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
	"strings"
	"syscall"
	"time"

	"sdwan/internal/auth"
	"sdwan/internal/control"
	"sdwan/internal/logging"
	"sdwan/internal/mail"
	"sdwan/internal/store"
	"sdwan/internal/store/sqlite"
	"sdwan/internal/token"
	"sdwan/internal/version"
	"sdwan/web"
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

	// 首次启动自举一个默认网络（ID=1），便于开箱即用。
	if _, err := st.Network(ctx, 1); err != nil {
		if err := st.UpsertNetwork(ctx, store.Network{
			ID: 1, Name: "default", DHCPv4: "10.0.0.0/24", DHCPv6: "fd00::/64",
		}); err != nil {
			return err
		}
		slog.Info("network bootstrapped", "net", 1)
	}

	// 账户体系：可选的非交互初始化（compose/自动化），否则等待控制台引导。
	acct, _ := st.(store.Accounts)
	if acct != nil {
		if err := bootstrapAdmin(ctx, acct, cfg.AdminUser, cfg.AdminPassword); err != nil {
			return err
		}
		if n, err := acct.CountUsers(ctx); err == nil && n == 0 {
			slog.Warn("admin console not initialized: open it to create the first administrator",
				"url", adminURL(cfg.AdminListen))
		}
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
			slog.Info("legacy admin token enabled")
		}
		var sender mail.Sender = mail.LogSender{Debug: cfg.MailLogSecret}
		if cfg.MailLogSecret {
			slog.Warn("mail log sender: 完整重置令牌将写入日志（-mail-log-secret 仅限调试）")
		}
		if cfg.SMTPAddr != "" {
			sender = mail.SMTPSender{Addr: cfg.SMTPAddr, User: cfg.SMTPUser, Pass: cfg.SMTPPass, From: cfg.MailFrom}
			slog.Info("password reset mail via smtp", "addr", cfg.SMTPAddr, "from", cfg.MailFrom)
		} else {
			slog.Info("password reset mail via log sender (no smtp configured)")
		}
		handler := control.NewAdminHandlerWithOptions(control.AdminOptions{
			Store:        st,
			Policy:       policy,
			WebRoot:      cfg.WebRoot,
			Static:       web.FS(),
			LegacyToken:  cfg.AdminToken,
			SecureLegacy: true,
			Mailer:       sender,
		})
		go func() {
			slog.Info("admin console listening", "addr", cfg.AdminListen, "url", adminURL(cfg.AdminListen))
			if err := http.ListenAndServe(cfg.AdminListen, handler); err != nil && !errors.Is(err, http.ErrServerClosed) {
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

// bootstrapAdmin 在没有账户且提供了用户名/密码时创建首个管理员。
func bootstrapAdmin(ctx context.Context, acct store.Accounts, username, password string) error {
	if username == "" && password == "" {
		return nil
	}
	n, err := acct.CountUsers(ctx)
	if err != nil {
		return err
	}
	if n > 0 {
		return nil
	}
	if err := auth.ValidateUsername(username); err != nil {
		return fmt.Errorf("admin-user: %w", err)
	}
	if err := auth.ValidatePassword(password); err != nil {
		return fmt.Errorf("admin-password: %w", err)
	}
	hash, err := auth.HashPassword(password)
	if err != nil {
		return err
	}
	now := time.Now().Unix()
	if _, err := acct.CreateUser(ctx, store.User{
		Username: username, PasswordHash: hash,
		Role: store.RoleAdmin, Status: store.StatusActive,
		CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		return err
	}
	slog.Info("bootstrap admin created", "username", username)
	return nil
}

// adminURL 把监听地址转成浏览器可访问的地址（0.0.0.0 替换为 127.0.0.1）。
func adminURL(listen string) string {
	if listen == "" {
		return ""
	}
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		return "http://" + listen
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	return "http://" + net.JoinHostPort(strings.Trim(host, "[]"), port) + "/"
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
