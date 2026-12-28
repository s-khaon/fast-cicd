// SPDX-License-Identifier: Apache-2.0

package api

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/google/uuid"

	"github.com/fast-cicd/fast-cicd/internal/authz"
	"github.com/fast-cicd/fast-cicd/internal/model"
	"github.com/fast-cicd/fast-cicd/internal/store"
)

const agentTokenPrefix = "fcag_"

// principal 表示当前请求主体：人类会话（user）或 Agent Token。
type principal struct {
	user   *model.User
	token  *model.AgentToken
	role   *model.Role
	method string
}

func (p *principal) isAgent() bool { return p != nil && p.token != nil }

func (p *principal) accountID() uuid.UUID {
	if p == nil {
		return uuid.Nil
	}
	if p.user != nil {
		return p.user.ID
	}
	if p.token != nil {
		return p.token.CreatedBy
	}
	return uuid.Nil
}

func principalFrom(ctx context.Context) *principal {
	if p, ok := ctx.Value(ctxPrincipal).(*principal); ok && p != nil {
		return p
	}
	if u := userFrom(ctx); u != nil {
		return &principal{user: u}
	}
	return nil
}

func agentTokenFrom(ctx context.Context) *model.AgentToken {
	p := principalFrom(ctx)
	if p == nil {
		return nil
	}
	return p.token
}

// accountID 返回写入 created_by 等人工外键时使用的用户 ID。
// Agent Token 没有用户身份，使用创建者 ID 以保留可追溯性；权限判定始终以 Token 自身为准。
func (s *Server) accountID(ctx context.Context) uuid.UUID {
	return principalFrom(ctx).accountID()
}

// agentTokenAllowedRoutes 是 Agent Token 可访问的路由白名单（method + chi RoutePattern）。
var agentTokenAllowedRoutes = map[string]string{
	"GET /api/v1/agent/me":                                                 "getAgentMe",
	"GET /api/v1/spaces":                                                   "listSpaces",
	"GET /api/v1/spaces/{sid}/projects":                                    "listProjects",
	"GET /api/v1/spaces/{sid}/projects/{pid}":                              "getProject",
	"GET /api/v1/spaces/{sid}/projects/{pid}/builds":                       "listProjectBuilds",
	"POST /api/v1/spaces/{sid}/projects/{pid}/builds":                      "triggerBuild",
	"GET /api/v1/spaces/{sid}/projects/{pid}/environments":                 "listProjectEnvironments",
	"GET /api/v1/spaces/{sid}/projects/{pid}/images":                       "listProjectImages",
	"POST /api/v1/spaces/{sid}/projects/{pid}/specs/generate":              "generateSpec",
	"POST /api/v1/spaces/{sid}/projects/{pid}/environments/{name}/promote": "promoteEnvironment",
	"GET /api/v1/spaces/{sid}/projects/{pid}/deployments":                  "listDeployments",
	"GET /api/v1/spaces/{sid}/projects/{pid}/approvals":                    "listApprovals",
	"POST /api/v1/spaces/{sid}/projects/{pid}/approvals/{aid}/cancel":      "cancelApproval",
	"GET /api/v1/builds/{bid}":                                             "getBuild",
	"GET /api/v1/builds/{bid}/logs":                                        "getBuildLogs",
	"POST /api/v1/builds/{bid}/cancel":                                     "cancelBuild",
	"GET /api/v1/specs/{spec_id}":                                          "getSpec",
	"PATCH /api/v1/specs/{spec_id}":                                        "patchSpec",
	"POST /api/v1/specs/{spec_id}/confirm":                                 "confirmSpec",
	"GET /api/v1/plans/{plan_hash}":                                        "getPlan",
	"GET /api/v1/plans/{plan_hash}/manifest":                               "getPlanManifest",
	"POST /api/v1/plans/{plan_hash}/deploy":                                "deployPlan",
	"GET /api/v1/deployments/{did}":                                        "getDeployment",
	"GET /api/v1/deployments/{did}/logs":                                   "getDeploymentLogs",
	"GET /api/v1/deployments/{did}/status":                                 "getDeploymentStatus",
	"GET /api/v1/deployments/{did}/diagnostics":                            "getDeploymentDiagnostics",
	"GET /api/v1/deployments/{did}/pods/{pod}/logs":                        "getPodLogs",
	"GET /api/v1/deployments/{did}/manifest":                               "getDeploymentManifest",
	"GET /api/v1/deployments/{did}/live-manifest":                          "getDeploymentLiveManifest",
	"POST /api/v1/deployments/{did}/rollback":                              "rollbackDeployment",
	"POST /api/v1/deployments/{did}/retry":                                 "retryDeployment",
}

var agentApprovalForbiddenRoutes = map[string]bool{
	"POST /api/v1/spaces/{sid}/projects/{pid}/approvals/{aid}/approve": true,
	"POST /api/v1/spaces/{sid}/projects/{pid}/approvals/{aid}/reject":  true,
	"POST /api/v1/spaces/{sid}/projects/{pid}/approvals/{aid}/execute": true,
}

func operationIDForRoute(method, pattern string) string {
	return agentTokenAllowedRoutes[strings.ToUpper(method)+" "+pattern]
}

// routePattern 是按路径段预编译的路由模板。
// 不能依赖 chi.RoutePattern：分组鉴权中间件运行在子路由匹配之前，嵌套路由只能看到 `/spaces/{sid}/*`。
type routePattern struct {
	key    string
	method string
	segs   []string
}

func compileRoutePatterns(keys []string) []routePattern {
	out := make([]routePattern, 0, len(keys))
	for _, key := range keys {
		method, path, ok := strings.Cut(key, " ")
		if !ok {
			continue
		}
		out = append(out, routePattern{
			key:    key,
			method: method,
			segs:   splitPathSegments(path),
		})
	}
	return out
}

func splitPathSegments(path string) []string {
	trimmed := strings.Trim(path, "/")
	if trimmed == "" {
		return nil
	}
	return strings.Split(trimmed, "/")
}

func (p routePattern) matches(method, path string) bool {
	if p.method != strings.ToUpper(method) {
		return false
	}
	segs := splitPathSegments(path)
	if len(segs) != len(p.segs) {
		return false
	}
	for i, pat := range p.segs {
		if strings.HasPrefix(pat, "{") && strings.HasSuffix(pat, "}") {
			if segs[i] == "" {
				return false
			}
			continue
		}
		if pat != segs[i] {
			return false
		}
	}
	return true
}

func matchRoutePattern(patterns []routePattern, method, path string) (string, bool) {
	// 优先匹配字面量路径，避免动态占位符抢占固定路径。
	var dynamicKey string
	for _, p := range patterns {
		if !p.matches(method, path) {
			continue
		}
		isDynamic := false
		for _, seg := range p.segs {
			if strings.HasPrefix(seg, "{") && strings.HasSuffix(seg, "}") {
				isDynamic = true
				break
			}
		}
		if !isDynamic {
			return p.key, true
		}
		if dynamicKey == "" {
			dynamicKey = p.key
		}
	}
	if dynamicKey != "" {
		return dynamicKey, true
	}
	return "", false
}

var agentAllowedRoutePatterns = func() []routePattern {
	keys := make([]string, 0, len(agentTokenAllowedRoutes))
	for key := range agentTokenAllowedRoutes {
		keys = append(keys, key)
	}
	return compileRoutePatterns(keys)
}()

var agentForbiddenRoutePatterns = func() []routePattern {
	keys := make([]string, 0, len(agentApprovalForbiddenRoutes))
	for key := range agentApprovalForbiddenRoutes {
		keys = append(keys, key)
	}
	return compileRoutePatterns(keys)
}()

type ctxAgentOperationID struct{}

func matchedAgentOperation(ctx context.Context) string {
	if op, ok := ctx.Value(ctxAgentOperationID{}).(string); ok {
		return op
	}
	return ""
}

// newAgentTokenSecret 生成 fcag_<token_id>_<secret> 与加盐 SHA-256 哈希。
func newAgentTokenSecret(tokenID uuid.UUID) (full, prefix, hash string, err error) {
	buf := make([]byte, 32)
	if _, err = rand.Read(buf); err != nil {
		return "", "", "", err
	}
	secret := base64.RawURLEncoding.EncodeToString(buf)
	salt := make([]byte, 16)
	if _, err = rand.Read(salt); err != nil {
		return "", "", "", err
	}
	sum := sha256.Sum256(append(salt, []byte(secret)...))
	idStr := tokenID.String()
	full = agentTokenPrefix + idStr + "_" + secret
	prefix = agentTokenPrefix + idStr[:4]
	hash = hex.EncodeToString(salt) + "$" + hex.EncodeToString(sum[:])
	return full, prefix, hash, nil
}

func verifyAgentSecret(stored, secret string) bool {
	parts := strings.SplitN(stored, "$", 2)
	if len(parts) != 2 {
		return false
	}
	salt, err := hex.DecodeString(parts[0])
	if err != nil {
		return false
	}
	expected, err := hex.DecodeString(parts[1])
	if err != nil {
		return false
	}
	sum := sha256.Sum256(append(salt, []byte(secret)...))
	return subtle.ConstantTimeCompare(sum[:], expected) == 1
}

func parseAgentToken(raw string) (uuid.UUID, string, bool) {
	if !strings.HasPrefix(raw, agentTokenPrefix) {
		return uuid.Nil, "", false
	}
	rest := strings.TrimPrefix(raw, agentTokenPrefix)
	parts := strings.SplitN(rest, "_", 2)
	if len(parts) != 2 || parts[1] == "" {
		return uuid.Nil, "", false
	}
	id, err := uuid.Parse(parts[0])
	if err != nil {
		return uuid.Nil, "", false
	}
	return id, parts[1], true
}

// authenticateAgentToken 校验 Token 存在、密钥匹配、未撤销、未过期，并刷新 last_used_at。
func (s *Server) authenticateAgentToken(r *http.Request, raw string) (model.AgentToken, int, string, string) {
	id, secret, ok := parseAgentToken(raw)
	if !ok {
		return model.AgentToken{}, http.StatusUnauthorized, CodeAuthRequired, "Agent Token 格式无效"
	}
	token, err := s.store.GetAgentToken(r.Context(), id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return model.AgentToken{}, http.StatusUnauthorized, CodeAuthRequired, "Agent Token 无效"
		}
		s.log.Error("load agent token failed", "error", err)
		return model.AgentToken{}, http.StatusInternalServerError, CodeInternal, "内部错误"
	}
	if !verifyAgentSecret(token.SecretHash, secret) {
		return model.AgentToken{}, http.StatusUnauthorized, CodeAuthRequired, "Agent Token 无效"
	}
	if token.RevokedAt != nil {
		return model.AgentToken{}, http.StatusUnauthorized, CodeAgentTokenRevoked, "Agent Token 已撤销"
	}
	now := s.now()
	if token.ExpiresAt != nil && !now.Before(*token.ExpiresAt) {
		return model.AgentToken{}, http.StatusUnauthorized, CodeAgentTokenExpired, "Agent Token 已过期"
	}
	if err := s.store.TouchAgentToken(r.Context(), token.ID, now); err != nil {
		s.log.Warn("update agent token last_used_at failed", "token_id", token.ID, "error", err)
	}
	token.LastUsedAt = &now
	return token, 0, "", ""
}

// withAgentAuth 包装 Agent Token 请求：校验路由白名单并应用写操作幂等。
func (s *Server) withAgentAuth(next http.Handler, token model.AgentToken) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, forbidden := matchRoutePattern(agentForbiddenRoutePatterns, r.Method, r.URL.Path); forbidden {
			writeError(w, r, http.StatusForbidden, CodeAgentApprovalForbidden, "Agent Token 不允许调用审批接口")
			return
		}
		key, ok := matchRoutePattern(agentAllowedRoutePatterns, r.Method, r.URL.Path)
		if !ok {
			writeError(w, r, http.StatusForbidden, CodeAgentScopeDenied, "Agent Token 不允许调用该接口")
			return
		}
		p := &principal{token: &token, method: r.Method}
		ctx := context.WithValue(r.Context(), ctxPrincipal, p)
		ctx = context.WithValue(ctx, ctxAgentOperationID{}, agentTokenAllowedRoutes[key])
		r = r.WithContext(ctx)
		if r.Method == http.MethodPost || r.Method == http.MethodPatch || r.Method == http.MethodPut || r.Method == http.MethodDelete {
			next = s.withIdempotency(next, token)
		}
		next.ServeHTTP(w, r)
	})
}

var (
	errAccessHidden           = errors.New("resource hidden")
	errAccessScopeDenied      = errors.New("agent scope denied")
	errAccessPermissionDenied = errors.New("permission denied")
)

func tokenAllowsProject(token *model.AgentToken, projectID uuid.UUID) bool {
	if len(token.ProjectIDs) == 0 {
		return true
	}
	for _, id := range token.ProjectIDs {
		if id == projectID {
			return true
		}
	}
	return false
}

// tokenAllowsEnv 判断环境是否在 Token 约束内；约束非空且环境名为空时 fail closed。
func tokenAllowsEnv(token *model.AgentToken, envName string) bool {
	if len(token.EnvironmentNames) == 0 {
		return true
	}
	if envName == "" {
		return false
	}
	for _, name := range token.EnvironmentNames {
		if name == envName {
			return true
		}
	}
	return false
}

func hasAny(perms []string, list []string) bool {
	if len(list) == 0 {
		return true
	}
	for _, p := range list {
		for _, x := range perms {
			if x == p {
				return true
			}
		}
	}
	return false
}

// checkSpaceAccess 统一判定人类/Agent Token 的有效权限、空间、项目与环境约束。
func (s *Server) checkSpaceAccess(ctx context.Context, spaceID, projectID uuid.UUID, envName string, envScoped bool, perms ...string) error {
	p := principalFrom(ctx)
	if p == nil {
		return errAccessPermissionDenied
	}
	if p.isAgent() {
		token := p.token
		if token.SpaceID != spaceID {
			return errAccessHidden
		}
		if !hasAny(perms, token.Scopes) {
			return errAccessScopeDenied
		}
		role := p.role
		if role == nil {
			loaded, err := s.store.GetRole(ctx, spaceID, token.RoleID)
			if err != nil {
				if errors.Is(err, store.ErrNotFound) {
					return errAccessPermissionDenied
				}
				return err
			}
			role = &loaded
		}
		allowed := false
		for _, perm := range perms {
			if authz.Has(*role, perm) {
				allowed = true
				break
			}
		}
		if !allowed {
			return errAccessPermissionDenied
		}
		if projectID != uuid.Nil && !tokenAllowsProject(token, projectID) {
			return errAccessHidden
		}
		if envScoped && !tokenAllowsEnv(token, envName) {
			return errAccessHidden
		}
		return nil
	}
	if p.user == nil {
		return errAccessPermissionDenied
	}
	m, err := s.store.GetMembership(ctx, spaceID, p.user.ID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return errAccessHidden
		}
		return err
	}
	role, err := s.store.GetRole(ctx, spaceID, m.RoleID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return errAccessPermissionDenied
		}
		return err
	}
	for _, perm := range perms {
		if authz.Has(role, perm) {
			return nil
		}
	}
	return errAccessPermissionDenied
}

// writeAccessError 将统一访问判定错误映射为稳定 HTTP 错误码。
func (s *Server) writeAccessError(w http.ResponseWriter, r *http.Request, err error, action string, perms []string) {
	switch {
	case errors.Is(err, errAccessHidden), errors.Is(err, store.ErrNotFound):
		writeError(w, r, http.StatusNotFound, CodeNotFound, "资源不存在")
	case errors.Is(err, errAccessScopeDenied):
		writeJSON(w, http.StatusForbidden, errorEnvelope{Error: errorBody{
			Code:                CodeAgentScopeDenied,
			Message:             "Agent Token 缺少所需 scope",
			Action:              action,
			RequiredPermissions: perms,
			RequestID:           middleware.GetReqID(r.Context()),
		}})
	case errors.Is(err, errAccessPermissionDenied):
		writePermissionForbidden(w, r, action, perms, "当前角色无权执行该操作")
	default:
		s.writeStoreError(w, r, err)
	}
}

// responseBuffer 捕获写操作响应，用于幂等落库与重放。
type responseBuffer struct {
	w      http.ResponseWriter
	status int
	body   bytes.Buffer
}

func (b *responseBuffer) Header() http.Header { return b.w.Header() }

func (b *responseBuffer) WriteHeader(status int) {
	if b.status == 0 {
		b.status = status
	}
}

func (b *responseBuffer) Write(p []byte) (int, error) {
	if b.status == 0 {
		b.status = http.StatusOK
	}
	return b.body.Write(p)
}

func (s *Server) withIdempotency(next http.Handler, token model.AgentToken) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
		if key == "" {
			next.ServeHTTP(w, r)
			return
		}
		if len(key) > 200 {
			writeError(w, r, http.StatusBadRequest, CodeValidation, "Idempotency-Key 过长")
			return
		}
		body, err := io.ReadAll(io.LimitReader(r.Body, maxBodyBytes+1))
		if err != nil {
			writeError(w, r, http.StatusBadRequest, CodeValidation, "无法读取请求体")
			return
		}
		if len(body) > maxBodyBytes {
			writeError(w, r, http.StatusRequestEntityTooLarge, CodeValidation, "请求体过大")
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		sum := sha256.Sum256([]byte(r.Method + "\n" + r.URL.RequestURI() + "\n" + string(body)))
		reqHash := hex.EncodeToString(sum[:])
		now := s.now()
		rec := store.IdempotencyRecord{
			TokenID:     token.ID,
			Method:      r.Method,
			Path:        r.URL.Path,
			Key:         key,
			RequestHash: reqHash,
			CreatedAt:   now,
			ExpiresAt:   now.Add(24 * time.Hour),
		}
		existing, created, err := s.store.BeginIdempotency(r.Context(), rec)
		if err != nil {
			s.writeStoreError(w, r, err)
			return
		}
		ctx := context.WithValue(r.Context(), ctxIdempotencyKey, key)
		if !created {
			if existing.RequestHash != reqHash {
				writeError(w, r, http.StatusConflict, CodeIdempotencyConflict, "Idempotency-Key 已用于不同的请求")
				return
			}
			if existing.State != "COMPLETED" {
				writeError(w, r, http.StatusConflict, CodeIdempotencyInProgress, "相同 Idempotency-Key 的请求仍在处理中")
				return
			}
			replayCtx := context.WithValue(ctx, ctxReplayed, true)
			s.auditAs(r.WithContext(replayCtx), nil, &token.SpaceID, "agent.idempotency.replay", "idempotency", key, "SUCCESS")
			if existing.ResponseContentType != "" {
				w.Header().Set("Content-Type", existing.ResponseContentType)
			}
			w.Header().Set("Idempotency-Replayed", "true")
			if existing.ResponseStatus == 0 {
				existing.ResponseStatus = http.StatusOK
			}
			w.WriteHeader(existing.ResponseStatus)
			_, _ = w.Write(existing.ResponseBody)
			return
		}

		defer func() {
			if rec := recover(); rec != nil {
				_ = s.store.DeleteIdempotency(context.Background(), token.ID, r.Method, r.URL.Path, key)
				panic(rec)
			}
		}()

		buf := &responseBuffer{w: w}
		next.ServeHTTP(buf, r.WithContext(ctx))
		status := buf.status
		if status == 0 {
			status = http.StatusOK
		}
		persist := (status >= 200 && status < 300) || status == http.StatusConflict
		if persist {
			if err := s.store.CompleteIdempotency(r.Context(), token.ID, r.Method, r.URL.Path, key, status, w.Header().Get("Content-Type"), buf.body.Bytes()); err != nil {
				s.log.Error("persist idempotency response failed", "error", err)
			}
		} else {
			_ = s.store.DeleteIdempotency(r.Context(), token.ID, r.Method, r.URL.Path, key)
		}
		w.WriteHeader(status)
		_, _ = w.Write(buf.body.Bytes())
	})
}

// applyAgentAudit 为 Agent Token 请求补充审计字段；人类请求保持原有字段。
func applyAgentAudit(ctx context.Context, e *model.AuditEvent) {
	p := principalFrom(ctx)
	if p == nil || !p.isAgent() {
		return
	}
	e.ActorID = nil
	e.ActorType = "agent_token"
	id := p.token.ID
	e.TokenID = &id
	e.TokenName = p.token.Name
	if v, ok := ctx.Value(ctxIdempotencyKey).(string); ok {
		e.IdempotencyKey = v
	}
	if replayed, ok := ctx.Value(ctxReplayed).(bool); ok && replayed {
		e.Replayed = true
	}
	if e.OperationID == "" {
		e.OperationID = matchedAgentOperation(ctx)
	}
	if e.OperationID == "" {
		pattern := ""
		if rctx := chi.RouteContext(ctx); rctx != nil {
			pattern = rctx.RoutePattern()
		}
		e.OperationID = operationIDForRoute(p.method, pattern)
	}
}

func agentTokenIDPtr(token *model.AgentToken) *uuid.UUID {
	if token == nil {
		return nil
	}
	id := token.ID
	return &id
}

func formatAgentTokenSummary(t model.AgentToken) string {
	return fmt.Sprintf("agent_token:%s", t.ID)
}
