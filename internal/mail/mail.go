// Package mail 是控制台的可替换邮件发送器。
//
// 默认使用 LogSender（写结构化日志，便于本地开发与找回密码排错）；
// 配置 SMTP 后使用 SMTPSender。接口很小，测试可注入内存实现。
package mail

import (
	"context"
	"errors"
	"log/slog"
	"net/smtp"
	"strings"
)

// Message 是一封纯文本邮件。
type Message struct {
	To      string
	Subject string
	Text    string
}

// Sender 是邮件发送接口。
type Sender interface {
	Send(ctx context.Context, msg Message) error
}

// LogSender 把邮件内容写入日志（默认实现）。
type LogSender struct {
	// Logger 为空时使用 slog.Default()。
	Logger *slog.Logger
}

func (s LogSender) Send(_ context.Context, msg Message) error {
	if strings.TrimSpace(msg.To) == "" {
		return errors.New("mail: recipient required")
	}
	logger := s.Logger
	if logger == nil {
		logger = slog.Default()
	}
	logger.Info("mail (log sender)",
		"to", msg.To,
		"subject", msg.Subject,
		"text", msg.Text,
	)
	return nil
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

// FakeSender 是测试/示例用的内存发送器（记录最近 100 封邮件）。
type FakeSender struct {
	Messages []Message
}

func (f *FakeSender) Send(_ context.Context, msg Message) error {
	f.Messages = append(f.Messages, msg)
	if len(f.Messages) > 100 {
		f.Messages = f.Messages[len(f.Messages)-100:]
	}
	return nil
}

// Last 返回最近一封邮件；没有时返回错误。
func (f *FakeSender) Last() (Message, error) {
	if len(f.Messages) == 0 {
		return Message{}, errors.New("mail: no messages")
	}
	return f.Messages[len(f.Messages)-1], nil
}

var _ Sender = LogSender{}
var _ Sender = SMTPSender{}
var _ Sender = (*FakeSender)(nil)
