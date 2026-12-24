// SPDX-License-Identifier: Apache-2.0

package api

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/fast-cicd/fast-cicd/internal/model"
	"github.com/fast-cicd/fast-cicd/internal/store"
)

const runnerOnlineWindow = 30 * time.Second

// cleanRunnerMeta 去掉控制字符并限制长度，避免 Runner 自报元信息污染审计/界面。
func cleanRunnerMeta(value string, max int) string {
	value = strings.TrimSpace(value)
	var b strings.Builder
	for _, r := range value {
		if r < 0x20 || r == 0x7f {
			continue
		}
		b.WriteRune(r)
	}
	runes := []rune(b.String())
	if len(runes) > max {
		return string(runes[:max])
	}
	return string(runes)
}

func runnerView(r model.Runner, now time.Time) model.Runner {
	if !r.LastSeenAt.IsZero() && now.Sub(r.LastSeenAt) <= runnerOnlineWindow {
		r.Status = "ONLINE"
	} else {
		r.Status = "OFFLINE"
	}
	return r
}

func (s *Server) handleListRunners(w http.ResponseWriter, r *http.Request) {
	_, ok := pathUUID(w, r, "sid", "资源不存在")
	if !ok {
		return
	}
	items, err := s.store.ListRunners(r.Context())
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	now := s.now()
	views := make([]model.Runner, 0, len(items))
	online := 0
	for _, item := range items {
		view := runnerView(item, now)
		if view.Status == "ONLINE" {
			online++
		}
		views = append(views, view)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items":                 views,
		"online":                online,
		"total":                 len(views),
		"offline_after_seconds": int(runnerOnlineWindow.Seconds()),
		"server_time":           now,
	})
}

func (s *Server) handleUpdateRunner(w http.ResponseWriter, r *http.Request) {
	sid, ok := pathUUID(w, r, "sid", "资源不存在")
	if !ok {
		return
	}
	runnerID := strings.TrimSpace(chi.URLParam(r, "rid"))
	if runnerID == "" || len(runnerID) > 128 {
		writeError(w, r, http.StatusNotFound, CodeNotFound, "资源不存在")
		return
	}
	var req struct {
		Draining *bool `json:"draining"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.Draining == nil {
		writeError(w, r, http.StatusBadRequest, CodeValidation, "必须提供 draining 布尔值")
		return
	}
	updated, err := s.store.SetRunnerDraining(r.Context(), runnerID, *req.Draining)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, r, http.StatusNotFound, CodeNotFound, "资源不存在")
			return
		}
		s.writeStoreError(w, r, err)
		return
	}
	action := "runner.undrain"
	if *req.Draining {
		action = "runner.drain"
	}
	s.audit(r, &sid, action, "runner", runnerID, "SUCCESS")
	writeJSON(w, http.StatusOK, map[string]any{"runner": runnerView(updated, s.now())})
}

// newRunnerToken 生成单 Runner 独立 Token：32 字节随机数；数据库只保存 SHA-256 哈希与 12 字符展示前缀。
func newRunnerToken() (token, prefix, hash string, err error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", "", "", err
	}
	token = "fcr_" + base64.RawURLEncoding.EncodeToString(raw)
	prefix = token[:12]
	return token, prefix, hashRunnerToken(token), nil
}

func hashRunnerToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func validRunnerIDParam(raw string) (string, bool) {
	runnerID := strings.TrimSpace(raw)
	if runnerID == "" || len(runnerID) > 128 || cleanRunnerMeta(runnerID, 128) != runnerID {
		return "", false
	}
	if strings.ContainsAny(runnerID, " \t\r\n/\\") {
		return "", false
	}
	return runnerID, true
}

// handleIssueRunnerToken 为指定 Runner ID 签发或轮换独立 Token；明文仅本次响应返回一次。
func (s *Server) handleIssueRunnerToken(w http.ResponseWriter, r *http.Request) {
	runnerID, ok := validRunnerIDParam(chi.URLParam(r, "rid"))
	if !ok {
		writeError(w, r, http.StatusBadRequest, CodeValidation, "runner_id 非法（1-128 字符，不能包含空白或路径分隔符）")
		return
	}
	token, prefix, hash, err := newRunnerToken()
	if err != nil {
		writeError(w, r, http.StatusInternalServerError, CodeInternal, "生成 Runner Token 失败")
		return
	}
	updated, rotated, err := s.store.IssueRunnerToken(r.Context(), runnerID, hash, prefix, s.now())
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	action := "runner.token.issue"
	code := http.StatusCreated
	if rotated {
		action = "runner.token.rotate"
		code = http.StatusOK
	}
	s.audit(r, nil, action, "runner", runnerID, "SUCCESS")
	writeJSON(w, code, map[string]any{
		"runner":  runnerView(updated, s.now()),
		"token":   token,
		"prefix":  prefix,
		"rotated": rotated,
	})
}

// handleRevokeRunnerToken 吊销指定 Runner 的独立 Token；旧 Token 立即失效，共享 Token 配置不受影响。
func (s *Server) handleRevokeRunnerToken(w http.ResponseWriter, r *http.Request) {
	runnerID, ok := validRunnerIDParam(chi.URLParam(r, "rid"))
	if !ok {
		writeError(w, r, http.StatusNotFound, CodeNotFound, "资源不存在")
		return
	}
	updated, err := s.store.RevokeRunnerToken(r.Context(), runnerID, s.now())
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, r, http.StatusNotFound, CodeNotFound, "Runner 不存在或没有可吊销的独立 Token")
			return
		}
		s.writeStoreError(w, r, err)
		return
	}
	s.audit(r, nil, "runner.token.revoke", "runner", runnerID, "SUCCESS")
	writeJSON(w, http.StatusOK, map[string]any{"runner": runnerView(updated, s.now())})
}

// resolveRunnerID 在独立 Token 模式下强制使用 Token 绑定的 Runner ID，拒绝请求体/请求头伪造其他 Runner。
func resolveRunnerID(w http.ResponseWriter, r *http.Request, bodyRunnerID string) (string, bool) {
	runnerID := strings.TrimSpace(bodyRunnerID)
	if bound := boundRunnerID(r); bound != "" {
		if runnerID != "" && runnerID != bound {
			writeError(w, r, http.StatusForbidden, "RUNNER_IDENTITY_MISMATCH", "Runner Token 与 runner_id 不匹配")
			return "", false
		}
		return bound, true
	}
	if runnerID == "" {
		runnerID = strings.TrimSpace(r.Header.Get("X-Runner-Id"))
	}
	return runnerID, true
}
