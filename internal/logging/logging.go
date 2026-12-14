// Package logging 统一日志级别与字段命名：level 由 -log-level 控制，输出到 stderr。
package logging

import (
	"log/slog"
	"os"
	"strings"
)

// Setup 构造并安装默认 logger；level 支持 debug/info/warn/error。
func Setup(level string) *slog.Logger {
	var lv slog.Level
	switch strings.ToLower(level) {
	case "debug":
		lv = slog.LevelDebug
	case "warn", "warning":
		lv = slog.LevelWarn
	case "error":
		lv = slog.LevelError
	default:
		lv = slog.LevelInfo
	}
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: lv}))
	slog.SetDefault(logger)
	return logger
}
