//go:build !mips && !mipsle && !mips64 && !mips64le

package main

import "flag"

// Config 是 control 进程的启动配置。
type Config struct {
	Listen      string
	AdminListen string
	Storage     string
	TokenKey    string
	WebRoot     string
	AdminToken  string
	LogLevel    string
}

func loadConfig(args []string) (Config, error) {
	fs := flag.NewFlagSet("control", flag.ContinueOnError)
	cfg := Config{}
	fs.StringVar(&cfg.Listen, "listen", "127.0.0.1:8443", "控制通道（WebSocket）监听地址")
	fs.StringVar(&cfg.AdminListen, "admin-listen", "127.0.0.1:8080", "管理 REST 监听地址，空字符串关闭")
	fs.StringVar(&cfg.Storage, "storage", "sdwan.db", "SQLite 数据库文件路径")
	fs.StringVar(&cfg.TokenKey, "token-key", "token.key", "中继令牌签名私钥（不存在则生成，公钥写入 .pub）")
	fs.StringVar(&cfg.WebRoot, "web-root", "web", "Web 控制台静态目录，空字符串关闭")
	fs.StringVar(&cfg.AdminToken, "admin-token", "", "管理 REST/控制台访问令牌（空表示不鉴权）")
	fs.StringVar(&cfg.LogLevel, "log-level", "info", "日志级别：debug/info/warn/error")

	if err := fs.Parse(args); err != nil {
		return Config{}, err
	}
	return cfg, nil
}
