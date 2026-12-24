// SPDX-License-Identifier: Apache-2.0

package auth

import (
	"strings"
	"testing"
)

func TestPasswordHashAndVerify(t *testing.T) {
	hash, err := HashPassword("correct-horse-battery")
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}
	if !strings.HasPrefix(hash, "$argon2id$") {
		t.Fatalf("unexpected hash format: %q", hash)
	}
	if strings.Contains(hash, "correct-horse-battery") {
		t.Fatal("哈希不应包含明文")
	}

	ok, err := VerifyPassword(hash, "correct-horse-battery")
	if err != nil || !ok {
		t.Fatalf("verify valid password: ok=%v err=%v", ok, err)
	}
	ok, err = VerifyPassword(hash, "wrong-password")
	if err != nil {
		t.Fatalf("verify wrong password: %v", err)
	}
	if ok {
		t.Fatal("错误密码应校验失败")
	}
}

func TestPasswordHashRejectsShort(t *testing.T) {
	if _, err := HashPassword("short"); err == nil {
		t.Fatal("expected error")
	}
}

func TestVerifyPasswordRejectsMalformed(t *testing.T) {
	if _, err := VerifyPassword("not-a-phc-hash", "whatever"); err == nil {
		t.Fatal("expected error")
	}
}

func TestSessionIssueAndVerify(t *testing.T) {
	m, err := NewSessionManager([]byte(strings.Repeat("k", 32)), 3600)
	if err != nil {
		t.Fatal(err)
	}
	token := m.Issue("user-1", 1000)
	got, err := m.Verify(token, 1200)
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if got.UserID != "user-1" || got.ExpiresAt != 4600 || got.IssuedAt != 1000 {
		t.Fatalf("unexpected token: %+v", got)
	}
	// 兼容旧三段式令牌：没有 iat 字段时用 exp - ttl 推导。
	legacyPayload := "user-1|4600|nonce"
	legacyToken := b64(legacyPayload) + "." + b64(string(m.sign(legacyPayload)))
	legacy, err := m.Verify(legacyToken, 1200)
	if err != nil || legacy.IssuedAt != 1000 || legacy.ExpiresAt != 4600 {
		t.Fatalf("legacy token = %+v err=%v", legacy, err)
	}
}

func TestSessionRejectsExpiredAndTampered(t *testing.T) {
	m, err := NewSessionManager([]byte(strings.Repeat("k", 32)), 60)
	if err != nil {
		t.Fatal(err)
	}
	token := m.Issue("user-1", 1000)

	if _, err := m.Verify(token, 1060); err == nil {
		t.Fatal("过期令牌应被拒绝")
	}

	other, _ := NewSessionManager([]byte(strings.Repeat("x", 32)), 60)
	if _, err := other.Verify(token, 1001); err == nil {
		t.Fatal("错误密钥签发的令牌应被拒绝")
	}

	if _, err := m.Verify(token+"x", 1001); err == nil {
		t.Fatal("篡改令牌应被拒绝")
	}
}

func TestSessionManagerRejectsWeakSecret(t *testing.T) {
	if _, err := NewSessionManager([]byte("short"), 60); err == nil {
		t.Fatal("expected error")
	}
}
