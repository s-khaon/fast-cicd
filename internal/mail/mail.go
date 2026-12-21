// SPDX-License-Identifier: Apache-2.0

// Package mail 提供可选 SMTP 邀请邮件发送；未配置时完全不参与请求链路。
package mail

import (
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"mime"
	"net"
	"net/smtp"
	"strconv"
	"strings"
	"time"

	"github.com/fast-cicd/fast-cicd/internal/netproxy"
)

// Config 是 SMTP 配置。Password 只从环境变量/Secret 注入，禁止写入日志。
type Config struct {
	Host     string
	Port     int
	Username string
	Password string
	From     string
	TLS      bool
	// Proxy 是控制面出网代理（HTTP CONNECT）；与 Runner 构建代理分离。
	Proxy netproxy.Config
}

// 发送错误分类：API 用稳定错误码告诉管理员下一步该改什么。
type ErrorKind string

const (
	KindNotConfigured ErrorKind = "SMTP_NOT_CONFIGURED"
	KindConnect       ErrorKind = "SMTP_CONNECT_FAILED"
	KindTLS           ErrorKind = "SMTP_TLS_FAILED"
	KindAuth          ErrorKind = "SMTP_AUTH_FAILED"
	KindSend          ErrorKind = "SMTP_SEND_FAILED"
)

// Error 是可分类的 SMTP 错误；Message 不包含密码等凭证。
type Error struct {
	Kind    ErrorKind
	Message string
	Err     error
}

func (e *Error) Error() string {
	if e.Err != nil {
		return e.Message + ": " + e.Err.Error()
	}
	return e.Message
}

func (e *Error) Unwrap() error { return e.Err }

func sendError(kind ErrorKind, message string, err error) error {
	return &Error{Kind: kind, Message: message, Err: err}
}

// KindOf 返回错误分类；未知错误统一归为发送失败。
func KindOf(err error) ErrorKind {
	var e *Error
	if errors.As(err, &e) {
		return e.Kind
	}
	return KindSend
}

// Sender 发送纯文本邮件。
type Sender interface {
	Send(ctx context.Context, to, subject, body string) error
}

// New 返回 SMTP Sender；Host 或 From 为空时返回 nil，表示未启用邮件。
func New(cfg Config) Sender {
	if strings.TrimSpace(cfg.Host) == "" || strings.TrimSpace(cfg.From) == "" {
		return nil
	}
	if cfg.Port == 0 {
		cfg.Port = 587
	}
	return &smtpSender{cfg: cfg}
}

type smtpSender struct {
	cfg Config
}

func (s *smtpSender) Send(ctx context.Context, to, subject, body string) error {
	to = strings.TrimSpace(to)
	if to == "" || strings.ContainsAny(to, "\r\n") {
		return sendError(KindSend, "收件人非法", nil)
	}
	if strings.ContainsAny(subject, "\r\n") || strings.ContainsAny(s.cfg.From, "\r\n") {
		return sendError(KindSend, "邮件头非法", nil)
	}
	addr := net.JoinHostPort(s.cfg.Host, strconv.Itoa(s.cfg.Port))
	dialCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	conn, err := s.cfg.Proxy.DialContext(dialCtx, "tcp", addr)
	if err != nil {
		return sendError(KindConnect, "连接 SMTP 失败", err)
	}
	if s.cfg.TLS && s.cfg.Port == 465 {
		tlsConn := tls.Client(conn, &tls.Config{ServerName: s.cfg.Host, MinVersion: tls.VersionTLS12})
		if err := tlsConn.HandshakeContext(dialCtx); err != nil {
			_ = conn.Close()
			return sendError(KindTLS, "SMTP TLS 握手失败", err)
		}
		conn = tlsConn
	}
	client, err := smtp.NewClient(conn, s.cfg.Host)
	if err != nil {
		_ = conn.Close()
		return sendError(KindConnect, "初始化 SMTP 失败", err)
	}
	defer func() { _ = client.Close() }()
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	} else {
		_ = conn.SetDeadline(time.Now().Add(20 * time.Second))
	}
	if s.cfg.TLS && s.cfg.Port != 465 {
		ok, _ := client.Extension("STARTTLS")
		if !ok {
			return sendError(KindTLS, "SMTP 服务器不支持 STARTTLS，拒绝明文发送", nil)
		}
		if err := client.StartTLS(&tls.Config{ServerName: s.cfg.Host, MinVersion: tls.VersionTLS12}); err != nil {
			return sendError(KindTLS, "SMTP STARTTLS 失败", err)
		}
	}
	if s.cfg.Username != "" {
		auth := smtp.PlainAuth("", s.cfg.Username, s.cfg.Password, s.cfg.Host)
		if err := client.Auth(auth); err != nil {
			return sendError(KindAuth, "SMTP 认证失败", err)
		}
	}
	if err := client.Mail(s.cfg.From); err != nil {
		return sendError(KindSend, "SMTP MAIL FROM 失败", err)
	}
	if err := client.Rcpt(to); err != nil {
		return sendError(KindSend, "SMTP RCPT TO 失败", err)
	}
	w, err := client.Data()
	if err != nil {
		return sendError(KindSend, "SMTP DATA 失败", err)
	}
	if _, err := w.Write(buildMessage(s.cfg.From, to, subject, body, time.Now())); err != nil {
		_ = w.Close()
		return sendError(KindSend, "写入邮件失败", err)
	}
	if err := w.Close(); err != nil {
		return sendError(KindSend, "发送邮件失败", err)
	}
	if err := client.Quit(); err != nil {
		return sendError(KindSend, "关闭 SMTP 会话失败", err)
	}
	return nil
}

func buildMessage(from, to, subject, body string, at time.Time) []byte {
	encodedBody := base64.StdEncoding.EncodeToString([]byte(body))
	var wrapped strings.Builder
	for len(encodedBody) > 76 {
		wrapped.WriteString(encodedBody[:76])
		wrapped.WriteString("\r\n")
		encodedBody = encodedBody[76:]
	}
	wrapped.WriteString(encodedBody)
	var b strings.Builder
	fmt.Fprintf(&b, "From: %s\r\n", from)
	fmt.Fprintf(&b, "To: %s\r\n", to)
	fmt.Fprintf(&b, "Date: %s\r\n", at.Format(time.RFC1123Z))
	fmt.Fprintf(&b, "Subject: %s\r\n", mime.QEncoding.Encode("utf-8", subject))
	b.WriteString("MIME-Version: 1.0\r\n")
	b.WriteString("Content-Type: text/plain; charset=UTF-8\r\n")
	b.WriteString("Content-Transfer-Encoding: base64\r\n")
	b.WriteString("\r\n")
	b.WriteString(wrapped.String())
	b.WriteString("\r\n")
	return []byte(b.String())
}
