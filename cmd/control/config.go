//go:build !mips && !mipsle && !mips64 && !mips64le

package main

import (
	"flag"
	"fmt"
)

// Config 是 control 进程的启动配置。
type Config struct {
	Listen      string
	AdminListen string
	Storage     string
	TokenKey    string
	WebRoot     string
	AdminToken  string
	// AdminUser/AdminPassword 用于非交互初始化首个管理员（仅当库中没有任何用户时生效）。
	AdminUser     string
	AdminPassword string
	// SMTP 配置；Addr 为空时密码找回邮件写入日志（LogSender）。
	SMTPAddr string
	SMTPUser string
	SMTPPass string
	MailFrom string
	// MailLogSecret 为 true 时，日志发送器输出完整重置令牌（仅调试用，默认打码）。
	MailLogSecret bool
	LogLevel      string
}

func loadConfig(args []string) (Config, error) {
	fs := flag.NewFlagSet("control", flag.ContinueOnError)
	cfg := Config{}
	fs.StringVar(&cfg.Listen, "listen", "127.0.0.1:8443", "控制通道（WebSocket）监听地址")
	fs.StringVar(&cfg.AdminListen, "admin-listen", "127.0.0.1:8080", "管理 REST/控制台监听地址，空字符串关闭")
	fs.StringVar(&cfg.Storage, "storage", "sdwan.db", "SQLite 数据库文件路径")
	fs.StringVar(&cfg.TokenKey, "token-key", "token.key", "中继令牌签名私钥（不存在则生成，公钥写入 .pub）")
	fs.StringVar(&cfg.WebRoot, "web-root", "", "Web 控制台静态目录；空表示使用二进制内嵌资源")
	fs.StringVar(&cfg.AdminToken, "admin-token", "", "兼容用的管理服务令牌（具备管理员权限）")
	fs.StringVar(&cfg.AdminUser, "admin-user", "", "首个管理员用户名（可选，仅首次启动生效）")
	fs.StringVar(&cfg.AdminPassword, "admin-password", "", "首个管理员密码（可选，仅首次启动生效）")
	fs.StringVar(&cfg.SMTPAddr, "smtp-addr", "", "SMTP 地址 host:port；为空时密码找回邮件写入日志")
	fs.StringVar(&cfg.SMTPUser, "smtp-user", "", "SMTP 用户名（可选）")
	fs.StringVar(&cfg.SMTPPass, "smtp-pass", "", "SMTP 密码（可选）")
	fs.StringVar(&cfg.MailFrom, "mail-from", "", "发件人地址（配置 SMTP 时必填）")
	fs.BoolVar(&cfg.MailLogSecret, "mail-log-secret", false,
		"调试用：日志发送器输出完整密码重置令牌（默认只输出掩码与指纹）")
	fs.StringVar(&cfg.LogLevel, "log-level", "info", "日志级别：debug/info/warn/error")

	if err := fs.Parse(args); err != nil {
		return Config{}, err
	}
	if (cfg.AdminUser == "") != (cfg.AdminPassword == "") {
		return Config{}, flag.ErrHelp
	}
	if cfg.SMTPAddr != "" && cfg.MailFrom == "" {
		return Config{}, fmt.Errorf("-smtp-addr 需要同时提供 -mail-from")
	}
	return cfg, nil
}
