// SPDX-License-Identifier: Apache-2.0

package mail

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestBuildMessageEncodesSubjectAndBody(t *testing.T) {
	raw := string(buildMessage("noreply@example.com", "user@example.com", "加入团队的邀请", "邀请链接 https://fast-cicd.example.com/#/invite/token", time.Unix(0, 0)))
	for _, want := range []string{
		"From: noreply@example.com",
		"To: user@example.com",
		"Subject: =?utf-8?q?",
		"Content-Type: text/plain; charset=UTF-8",
		"Content-Transfer-Encoding: base64",
	} {
		if !strings.Contains(raw, want) {
			t.Fatalf("message missing %q:\n%s", want, raw)
		}
	}
}

func TestNewDisabledWithoutHostOrFrom(t *testing.T) {
	if New(Config{Host: "smtp.example.com"}) != nil {
		t.Fatal("from is required")
	}
	if New(Config{From: "noreply@example.com"}) != nil {
		t.Fatal("host is required")
	}
	if sender := New(Config{Host: "smtp.example.com", From: "noreply@example.com"}); sender == nil {
		t.Fatal("sender should be enabled")
	}
}

func TestKindOfClassifiesErrors(t *testing.T) {
	cases := []struct {
		kind ErrorKind
		err  error
	}{
		{KindAuth, sendError(KindAuth, "认证失败", errors.New("535"))},
		{KindConnect, sendError(KindConnect, "连接失败", errors.New("refused"))},
		{KindTLS, sendError(KindTLS, "TLS 失败", errors.New("handshake"))},
		{KindSend, sendError(KindSend, "发送失败", nil)},
		{KindSend, errors.New("unknown")},
	}
	for _, tc := range cases {
		if got := KindOf(tc.err); got != tc.kind {
			t.Fatalf("KindOf(%v) = %s, want %s", tc.err, got, tc.kind)
		}
	}
	if strings.Contains(sendError(KindAuth, "认证失败", errors.New("535")).Error(), "password") {
		t.Fatal("mail error must not contain credentials")
	}
}
