// SPDX-License-Identifier: Apache-2.0

package api

import (
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	openapicontract "github.com/fast-cicd/fast-cicd/api"
	"github.com/fast-cicd/fast-cicd/internal/authz"
)

type openAPIDoc struct {
	OpenAPI string                          `yaml:"openapi"`
	Paths   map[string]map[string]yaml.Node `yaml:"paths"`
}

type apiShape struct {
	OperationID string           `yaml:"operationId"`
	XAgent      map[string]any   `yaml:"x-agent"`
	Parameters  []map[string]any `yaml:"parameters"`
}

func TestOpenAPIContractMatchesAgentRoutes(t *testing.T) {
	var doc openAPIDoc
	if err := yaml.Unmarshal(openapicontract.Spec, &doc); err != nil {
		t.Fatalf("openapi.yaml 解析失败: %v", err)
	}
	if !strings.HasPrefix(doc.OpenAPI, "3.1") {
		t.Fatalf("OpenAPI 版本必须是 3.1.x，得到 %q", doc.OpenAPI)
	}
	seenIDs := map[string]string{}
	specOps := map[string]string{} // "METHOD /path" => operationId
	for path, methods := range doc.Paths {
		for rawMethod, node := range methods {
			method := strings.ToUpper(rawMethod)
			switch method {
			case "GET", "POST", "PUT", "PATCH", "DELETE":
			default:
				continue
			}
			var op apiShape
			if err := node.Decode(&op); err != nil {
				t.Fatalf("解析 %s %s 失败: %v", method, path, err)
			}
			if op.OperationID == "" {
				t.Fatalf("%s %s 缺少 operationId", method, path)
			}
			if prev, dup := seenIDs[op.OperationID]; dup {
				t.Fatalf("operationId 重复: %s 同时出现在 %s 和 %s %s", op.OperationID, prev, method, path)
			}
			seenIDs[op.OperationID] = method + " " + path
			specOps[method+" /api/v1"+path] = op.OperationID
			validateXAgent(t, method, path, op)
		}
	}

	for route, opID := range agentTokenAllowedRoutes {
		specID, ok := specOps[route]
		if !ok {
			t.Fatalf("Agent 白名单路由 %s 未出现在 OpenAPI 契约中", route)
		}
		if specID != opID {
			t.Fatalf("路由 %s operationId 不一致：代码=%s 契约=%s", route, opID, specID)
		}
	}
	for route, opID := range specOps {
		if opID == "getVersion" {
			continue
		}
		if got, ok := agentTokenAllowedRoutes[route]; !ok {
			t.Fatalf("OpenAPI 契约操作 %s (%s) 未在 Agent 白名单中声明", opID, route)
		} else if got != opID {
			t.Fatalf("OpenAPI 操作 %s (%s) 与白名单 operationId %s 不一致", opID, route, got)
		}
	}
}

func validateXAgent(t *testing.T, method, path string, op apiShape) {
	t.Helper()
	if len(op.XAgent) == 0 {
		t.Fatalf("%s %s 缺少 x-agent 扩展", method, path)
	}
	scope, _ := op.XAgent["scope"].(string)
	if scope == "" {
		t.Fatalf("%s %s x-agent 缺少 scope", method, path)
	}
	if scope != "public" && !authz.IsAgentScope(scope) {
		t.Fatalf("%s %s 声明了非法 scope %q", method, path, scope)
	}
	mutating, hasMutating := op.XAgent["mutating"].(bool)
	if !hasMutating {
		t.Fatalf("%s %s x-agent 缺少 mutating", method, path)
	}
	idempotent, hasIdem := op.XAgent["idempotent"].(bool)
	if !hasIdem {
		t.Fatalf("%s %s x-agent 缺少 idempotent", method, path)
	}
	if mutating && !idempotent {
		t.Fatalf("%s %s 是 mutating 操作，必须声明 idempotent: true", method, path)
	}
	if !mutating && idempotent {
		t.Fatalf("%s %s 是只读操作，不应声明 idempotent: true", method, path)
	}
	if mutating && scope == "public" {
		t.Fatalf("%s %s 是 mutating 操作，不能声明 scope: public", method, path)
	}
	if mutating && method == "POST" {
		found := false
		for _, p := range op.Parameters {
			if ref, _ := p["$ref"].(string); strings.Contains(ref, "IdempotencyKey") {
				found = true
			}
			if name, _ := p["name"].(string); name == "Idempotency-Key" {
				found = true
			}
		}
		if !found {
			t.Fatalf("%s %s 缺少 Idempotency-Key 参数声明", method, path)
		}
	}
	for _, key := range []string{"danger", "approval", "cli"} {
		if v, _ := op.XAgent[key].(string); v == "" {
			t.Fatalf("%s %s x-agent 缺少 %s", method, path, key)
		}
	}
}
