package main

import (
	"flag"
)

var regionFlag uint

// Config 是 relay 进程的启动配置。
type Config struct {
	Listen   string
	RegionID uint32
	TokenPub string
	Cert     string
	Key      string
	LogLevel string
}

func loadConfig(args []string) (Config, error) {
	fs := flag.NewFlagSet("relay", flag.ContinueOnError)
	cfg := Config{}
	fs.StringVar(&cfg.Listen, "listen", "127.0.0.1:9443", "中继监听地址")
	fs.UintVar(&regionFlag, "region", 1, "所属区域编号")
	fs.StringVar(&cfg.TokenPub, "token-pub", "token.key.pub", "控制面令牌验签公钥文件")
	fs.StringVar(&cfg.Cert, "tls-cert", "", "TLS 证书文件（与 -tls-key 同时给出时启用 TLS）")
	fs.StringVar(&cfg.Key, "tls-key", "", "TLS 私钥文件")
	fs.StringVar(&cfg.LogLevel, "log-level", "info", "日志级别：debug/info/warn/error")

	if err := fs.Parse(args); err != nil {
		return Config{}, err
	}
	cfg.RegionID = uint32(regionFlag)
	return cfg, nil
}
