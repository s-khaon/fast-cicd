// SPDX-License-Identifier: Apache-2.0

package notify

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestFeishuSend(t *testing.T) {
	var got feishuBody
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &got)
		_, _ = w.Write([]byte(`{"code":0,"msg":"success"}`))
	}))
	defer srv.Close()

	sender := NewWebhookSender(srv.Client())
	msg := Message{Title: "构建成功", Lines: []string{"项目：demo", "构建：abc123"}, URL: "https://example.com/x"}
	if err := sender.Send(context.Background(), KindFeishu, srv.URL, "test-secret", msg); err != nil {
		t.Fatalf("send: %v", err)
	}
	if got.MsgType != "text" || got.Timestamp == "" || got.Sign == "" {
		t.Fatalf("feishu body = %+v", got)
	}
	text, _ := got.Content["text"].(string)
	for _, want := range []string{"构建成功", "项目：demo", "https://example.com/x"} {
		if !strings.Contains(text, want) {
			t.Fatalf("text missing %q: %s", want, text)
		}
	}
}

func TestFeishuBusinessError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"code":19021,"msg":"sign match fail"}`))
	}))
	defer srv.Close()
	err := NewWebhookSender(srv.Client()).Send(context.Background(), KindFeishu, srv.URL, "bad", Message{Title: "x"})
	if err == nil || !strings.Contains(err.Error(), "sign match fail") {
		t.Fatalf("err = %v", err)
	}
}

func TestDingTalkSendAddsSignature(t *testing.T) {
	var query string
	var got dingTalkBody
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query = r.URL.RawQuery
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &got)
		_, _ = w.Write([]byte(`{"errcode":0}`))
	}))
	defer srv.Close()
	if err := NewWebhookSender(srv.Client()).Send(context.Background(), KindDingTalk, srv.URL+"?access_token=abc", "sec", Message{Title: "发布失败"}); err != nil {
		t.Fatalf("send: %v", err)
	}
	if !strings.Contains(query, "access_token=abc") || !strings.Contains(query, "timestamp=") || !strings.Contains(query, "sign=") {
		t.Fatalf("query = %s", query)
	}
	if got.MsgType != "markdown" || !strings.Contains(got.Markdown["text"], "发布失败") {
		t.Fatalf("body = %+v", got)
	}
}

func TestRejectInvalidChannel(t *testing.T) {
	sender := NewWebhookSender(nil)
	for _, target := range []string{"", "ftp://example.com/hook", "/relative"} {
		if err := sender.Send(context.Background(), KindFeishu, target, "", Message{Title: "x"}); err == nil {
			t.Fatalf("target %q should be rejected", target)
		}
	}
	if err := sender.Send(context.Background(), "slack", "https://example.com/hook", "", Message{Title: "x"}); err == nil {
		t.Fatal("unsupported kind should be rejected")
	}
}
