// SPDX-License-Identifier: Apache-2.0

package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"strconv"
	"strings"
)

// SessionToken 描述已校验的令牌载荷。
// IssuedAt 优先读取 payload 中的签发时间；兼容旧的三段式令牌（exp - ttl 推导）。
type SessionToken struct {
	UserID    string
	ExpiresAt int64
	IssuedAt  int64
}

// SessionManager 签发并校验 HMAC-SHA256 会话令牌。
type SessionManager struct {
	secret []byte
	ttl    int64
}

// NewSessionManager 构造会话管理器，ttlSeconds 为令牌有效期（秒）。
func NewSessionManager(secret []byte, ttlSeconds int64) (*SessionManager, error) {
	if len(secret) < 32 {
		return nil, errors.New("会话密钥至少需要 32 字节")
	}
	if ttlSeconds <= 0 {
		return nil, errors.New("会话有效期必须为正数")
	}
	return &SessionManager{secret: secret, ttl: ttlSeconds}, nil
}

// Issue 为指定用户签发令牌。
func (m *SessionManager) Issue(userID string, nowUnix int64) string {
	exp := nowUnix + m.ttl
	payload := userID + "|" + strconv.FormatInt(exp, 10) + "|" + strconv.FormatInt(nowUnix, 10) + "|" + randomNonce()
	return b64(payload) + "." + b64(string(m.sign(payload)))
}

// Verify 校验令牌签名与有效期。
func (m *SessionManager) Verify(token string, nowUnix int64) (SessionToken, error) {
	payloadPart, sigPart, ok := strings.Cut(token, ".")
	if !ok {
		return SessionToken{}, errors.New("会话令牌格式非法")
	}
	payload, err := unb64(payloadPart)
	if err != nil {
		return SessionToken{}, errors.New("会话令牌载荷非法")
	}
	sig, err := unb64(sigPart)
	if err != nil {
		return SessionToken{}, errors.New("会话令牌签名非法")
	}
	if subtle.ConstantTimeCompare([]byte(sig), m.sign(payload)) != 1 {
		return SessionToken{}, errors.New("会话令牌签名不匹配")
	}
	fields := strings.Split(payload, "|")
	if len(fields) != 3 && len(fields) != 4 {
		return SessionToken{}, errors.New("会话令牌载荷结构非法")
	}
	exp, err := strconv.ParseInt(fields[1], 10, 64)
	if err != nil {
		return SessionToken{}, errors.New("会话令牌有效期非法")
	}
	if nowUnix >= exp {
		return SessionToken{}, errors.New("会话已过期")
	}
	issuedAt := exp - m.ttl
	if len(fields) == 4 {
		issuedAt, err = strconv.ParseInt(fields[2], 10, 64)
		if err != nil {
			return SessionToken{}, errors.New("会话令牌签发时间非法")
		}
	}
	return SessionToken{UserID: fields[0], ExpiresAt: exp, IssuedAt: issuedAt}, nil
}

func (m *SessionManager) sign(payload string) []byte {
	mac := hmac.New(sha256.New, m.secret)
	mac.Write([]byte(payload))
	return mac.Sum(nil)
}

func b64(s string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(s))
}

func unb64(s string) (string, error) {
	raw, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

func randomNonce() string {
	buf := make([]byte, 12)
	if _, err := rand.Read(buf); err != nil {
		return strconv.FormatInt(int64(len(buf)), 10)
	}
	return base64.RawURLEncoding.EncodeToString(buf)
}

func stringsSplit(s string) []string {
	return strings.Split(s, "$")
}
