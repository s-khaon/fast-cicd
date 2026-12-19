// SPDX-License-Identifier: Apache-2.0

// Package crypto 提供凭证加密能力：AES-256-GCM，AAD 绑定空间与凭证 ID。
package crypto

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strings"
)

const (
	keySize   = 32
	version   = "v1"
	nonceSize = 12
)

// Encryptor 是线程安全的凭证加解密器。
type Encryptor struct {
	aead cipher.AEAD
}

// New 使用 32 字节主密钥构造加密器。
func New(masterKey []byte) (*Encryptor, error) {
	if len(masterKey) != keySize {
		return nil, fmt.Errorf("主密钥长度必须为 %d 字节", keySize)
	}
	block, err := aes.NewCipher(masterKey)
	if err != nil {
		return nil, fmt.Errorf("初始化 AES: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("初始化 GCM: %w", err)
	}
	return &Encryptor{aead: aead}, nil
}

// Encrypt 返回 "v1:" + base64(nonce || ciphertext)，AAD 必须与解密时一致。
func (e *Encryptor) Encrypt(plaintext []byte, aad string) (string, error) {
	nonce := make([]byte, nonceSize)
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", fmt.Errorf("生成 nonce: %w", err)
	}
	sealed := e.aead.Seal(nil, nonce, plaintext, []byte(aad))
	out := make([]byte, 0, len(nonce)+len(sealed))
	out = append(out, nonce...)
	out = append(out, sealed...)
	return version + ":" + base64.StdEncoding.EncodeToString(out), nil
}

// Decrypt 校验 AAD 并解密。
func (e *Encryptor) Decrypt(encoded, aad string) ([]byte, error) {
	prefix, body, ok := strings.Cut(encoded, ":")
	if !ok || prefix != version {
		return nil, errors.New("凭证密文版本不受支持")
	}
	raw, err := base64.StdEncoding.DecodeString(body)
	if err != nil {
		return nil, errors.New("凭证密文不是合法 base64")
	}
	if len(raw) <= nonceSize {
		return nil, errors.New("凭证密文长度非法")
	}
	plaintext, err := e.aead.Open(nil, raw[:nonceSize], raw[nonceSize:], []byte(aad))
	if err != nil {
		return nil, errors.New("凭证解密失败：AAD 不匹配或密文被篡改")
	}
	return plaintext, nil
}

// Fingerprint 返回不可逆的凭证指纹，用于列表展示与去重比对。
func Fingerprint(plaintext []byte) string {
	sum := sha256.Sum256(plaintext)
	return "sha256:" + hex.EncodeToString(sum[:8])
}
