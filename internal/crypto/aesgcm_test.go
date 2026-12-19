// SPDX-License-Identifier: Apache-2.0

package crypto

import (
	"bytes"
	"strings"
	"testing"
)

func newTestEncryptor(t *testing.T) *Encryptor {
	t.Helper()
	e, err := New(bytes.Repeat([]byte{0x42}, 32))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return e
}

func TestEncryptDecryptRoundTrip(t *testing.T) {
	e := newTestEncryptor(t)
	plaintext := []byte(`{"token":"super-secret"}`)
	aad := "space-1:credential-1"

	enc, err := e.Encrypt(plaintext, aad)
	if err != nil {
		t.Fatalf("Encrypt: %v", err)
	}
	if strings.Contains(enc, "super-secret") {
		t.Fatal("密文不应包含明文")
	}
	if !strings.HasPrefix(enc, "v1:") {
		t.Fatalf("缺少版本前缀: %q", enc)
	}

	got, err := e.Decrypt(enc, aad)
	if err != nil {
		t.Fatalf("Decrypt: %v", err)
	}
	if !bytes.Equal(got, plaintext) {
		t.Fatalf("roundtrip mismatch: %q", got)
	}
}

func TestDecryptRejectsWrongAAD(t *testing.T) {
	e := newTestEncryptor(t)
	enc, err := e.Encrypt([]byte("payload"), "space-1:cred-1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.Decrypt(enc, "space-2:cred-1"); err == nil {
		t.Fatal("AAD 不匹配时应解密失败")
	}
}

func TestDecryptRejectsTamperedCiphertext(t *testing.T) {
	e := newTestEncryptor(t)
	enc, err := e.Encrypt([]byte("payload"), "aad")
	if err != nil {
		t.Fatal(err)
	}
	// 翻转 base64 内容中的一个字符。
	body := []byte(enc)
	idx := len(body) - 3
	if body[idx] == 'A' {
		body[idx] = 'B'
	} else {
		body[idx] = 'A'
	}
	if _, err := e.Decrypt(string(body), "aad"); err == nil {
		t.Fatal("篡改密文应解密失败")
	}
}

func TestNewRejectsWrongKeySize(t *testing.T) {
	if _, err := New([]byte("short")); err == nil {
		t.Fatal("expected error")
	}
}

func TestFingerprintStableAndNonReversible(t *testing.T) {
	a := Fingerprint([]byte("secret-value"))
	b := Fingerprint([]byte("secret-value"))
	c := Fingerprint([]byte("secret-value-2"))
	if a != b {
		t.Fatal("相同输入指纹应一致")
	}
	if a == c {
		t.Fatal("不同输入指纹应不同")
	}
	if strings.Contains(a, "secret") {
		t.Fatal("指纹不应包含明文")
	}
	if !strings.HasPrefix(a, "sha256:") {
		t.Fatalf("指纹格式非法: %q", a)
	}
}
