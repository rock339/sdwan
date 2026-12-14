// Package mail 是控制台的可替换邮件发送器。
//
// 默认使用 LogSender（写结构化日志，便于本地开发与找回密码排错）；
// 配置 SMTP 后使用 SMTPSender。接口很小，测试可注入内存实现。
package mail

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log/slog"
	"net/smtp"
	"strings"
)

// Message 是一封纯文本邮件。
// Secret 是正文里出现的敏感串（如密码重置令牌）：SMTP 原样发送，
// 日志发送器默认把它替换成掩码，避免凭据落进日志聚合。
type Message struct {
	To      string
	Subject string
	Text    string
	Secret  string
}

// Sender 是邮件发送接口。
type Sender interface {
	Send(ctx context.Context, msg Message) error
}

// LogSender 把邮件内容写入日志（默认实现）。
type LogSender struct {
	// Logger 为空时使用 slog.Default()。
	Logger *slog.Logger
	// Debug 为 true 时输出完整 Secret（仅本地调试，生产禁止打开）。
	Debug bool
}

func (s LogSender) Send(_ context.Context, msg Message) error {
	if strings.TrimSpace(msg.To) == "" {
		return errors.New("mail: recipient required")
	}
	logger := s.Logger
	if logger == nil {
		logger = slog.Default()
	}
	text := msg.Text
	if msg.Secret != "" && !s.Debug {
		text = strings.ReplaceAll(text, msg.Secret, MaskSecret(msg.Secret))
	}
	logger.Info("mail (log sender)",
		"to", msg.To,
		"subject", msg.Subject,
		"text", text,
	)
	return nil
}

// MaskSecret 返回可安全落日志的掩码：保留前 4 位便于人工比对，其余用 SHA-256 指纹代替。
// 例：abcd…9f3c1e52
func MaskSecret(secret string) string {
	if secret == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(secret))
	prefix := secret
	if len(prefix) > 4 {
		prefix = prefix[:4]
	}
	return prefix + "…" + hex.EncodeToString(sum[:4])
}

// SMTPSender 通过 SMTP 发送纯文本邮件。
// 支持 STARTTLS（服务端广告时由 net/smtp 自动升级）；不支持隐式 TLS（465）。
type SMTPSender struct {
	Addr string // host:port
	User string
	Pass string
	From string
}

func (s SMTPSender) Send(ctx context.Context, msg Message) error {
	if s.Addr == "" || s.From == "" {
		return errors.New("mail: smtp addr/from required")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	var auth smtp.Auth
	if s.User != "" {
		host := s.Addr
		if i := strings.LastIndex(host, ":"); i > 0 {
			host = host[:i]
		}
		auth = smtp.PlainAuth("", s.User, s.Pass, host)
	}
	body := buildMessage(s.From, msg)
	errCh := make(chan error, 1)
	go func() {
		errCh <- smtp.SendMail(s.Addr, auth, s.From, []string{msg.To}, []byte(body))
	}()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case err := <-errCh:
		return err
	}
}

func buildMessage(from string, msg Message) string {
	var b strings.Builder
	b.WriteString("From: " + from + "\r\n")
	b.WriteString("To: " + msg.To + "\r\n")
	b.WriteString("Subject: " + msg.Subject + "\r\n")
	b.WriteString("MIME-Version: 1.0\r\n")
	b.WriteString("Content-Type: text/plain; charset=UTF-8\r\n\r\n")
	b.WriteString(msg.Text)
	b.WriteString("\r\n")
	return b.String()
}

var _ Sender = LogSender{}
var _ Sender = SMTPSender{}
