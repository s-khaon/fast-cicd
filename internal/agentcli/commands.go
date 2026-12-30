// SPDX-License-Identifier: Apache-2.0

package agentcli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
)

// waitPollInterval 是 --wait 轮询间隔；测试可覆盖。
var waitPollInterval = 2 * time.Second

func randomUUID() (string, error) {
	id, err := uuid.NewRandom()
	if err != nil {
		return "", err
	}
	return id.String(), nil
}

type commandSpec struct {
	flags    map[string]flagKind
	mutating bool
	// noToken 表示命令不要求已有 Agent Token（例如 auth login）。
	noToken bool
	usage   string
	run     func(*App, *Flags, []string, func(bool) (string, error)) int
}

var commandTree = map[string]map[string]commandSpec{}

func init() {
	commandTree = map[string]map[string]commandSpec{
		"auth": {
			"whoami": {flags: map[string]flagKind{}, usage: "fast-cicd auth whoami [--json]", run: runAuthWhoami},
			"login": {noToken: true, flags: map[string]flagKind{
				"no-wait": flagBool, "wait": flagBool, "device-code": flagString, "name": flagString,
			}, usage: "fast-cicd auth login [--server URL] [--name NAME] [--no-wait] [--wait --device-code CODE] [--json]", run: runAuthLogin},
		},
		"project": {
			"list": {flags: map[string]flagKind{}, usage: "fast-cicd project list [--json]", run: runProjectList},
			"get":  {flags: map[string]flagKind{}, usage: "fast-cicd project get <project-id> [--json]", run: runProjectGet},
			"envs": {flags: map[string]flagKind{}, usage: "fast-cicd project envs <project-id> [--json]", run: runProjectEnvs},
			"images": {flags: map[string]flagKind{}, usage: "fast-cicd project images <project-id> [--json]",
				run: runProjectImages},
		},
		"build": {
			"list": {flags: map[string]flagKind{"limit": flagString, "cursor": flagString, "ref": flagString, "status": flagString},
				usage: "fast-cicd build list <project-id> [--limit 50] [--cursor CURSOR] [--ref REF] [--status STATUS] [--json]", run: runBuildList},
			"trigger": {mutating: true, flags: map[string]flagKind{
				"project": flagString, "ref": flagString, "dockerfile": flagMulti, "image-repo": flagString,
				"tag": flagMulti, "build-arg": flagMulti, "credential": flagString, "wait": flagBool,
			}, usage: "fast-cicd build trigger --project <project-id> --ref <ref> [--dockerfile <path> ...] [--image-repo <repo>] [--tag <tag> ...] [--build-arg KEY=VALUE ...] [--credential <id>] [--idempotency-key <key>] [--wait] [--json]",
				run: runBuildTrigger},
			"get": {flags: map[string]flagKind{}, usage: "fast-cicd build get <build-id> [--json]", run: runBuildGet},
			"wait": {flags: map[string]flagKind{}, usage: "fast-cicd build wait <build-id> [--json]",
				run: runBuildWait},
			"logs": {flags: map[string]flagKind{"tail": flagString}, usage: "fast-cicd build logs <build-id> [--tail N] [--json]",
				run: runBuildLogs},
			"cancel": {mutating: true, flags: map[string]flagKind{}, usage: "fast-cicd build cancel <build-id> [--idempotency-key <key>] [--json]",
				run: runBuildCancel},
		},
		"deploy": {
			"plan": {mutating: true, flags: map[string]flagKind{
				"project": flagString, "environment": flagString, "build": flagString, "artifact": flagString,
				"ingress-host": flagString, "sync-cluster": flagBool, "spec-file": flagString,
				"set-env": flagMulti, "unset-env": flagMulti, "ai-provider": flagString,
			}, usage: "fast-cicd deploy plan --project <project-id> --environment <env> [--build <build-id>] [--artifact <artifact-id>] [--ingress-host <host>] [--sync-cluster=false] [--spec-file <appspec-patch.json>] [--set-env KEY=VALUE|KEY=@secret/NAME/KEY|KEY=@configmap/NAME/KEY ...] [--unset-env KEY ...] [--json]",
				run: runDeployPlan},
			"show-plan": {flags: map[string]flagKind{}, usage: "fast-cicd deploy show-plan <plan-hash> [--json]", run: runDeployShowPlan},
			"diff":      {flags: map[string]flagKind{}, usage: "fast-cicd deploy diff <plan-hash> [--json]", run: runDeployDiff},
			"apply": {mutating: true, flags: map[string]flagKind{"apply": flagBool, "wait": flagBool},
				usage: "fast-cicd deploy apply <plan-hash> --apply [--idempotency-key <key>] [--wait] [--json]", run: runDeployApply},
			"promote": {mutating: true, flags: map[string]flagKind{
				"project": flagString, "to": flagString, "from-deployment": flagString,
				"ingress-host": flagString, "apply": flagBool, "wait": flagBool,
			}, usage: "fast-cicd deploy promote --project <project-id> --to <env> [--from-deployment <deployment-id>] [--ingress-host <host>] [--apply] [--idempotency-key <key>] [--wait] [--json]",
				run: runDeployPromote},
			"list": {flags: map[string]flagKind{"environment": flagString, "status": flagString, "limit": flagString, "cursor": flagString},
				usage: "fast-cicd deploy list <project-id> [--environment <env>] [--status <status>] [--limit 50] [--cursor CURSOR] [--json]",
				run:   runDeployList},
			"get": {flags: map[string]flagKind{}, usage: "fast-cicd deploy get <deployment-id> [--json]", run: runDeployGet},
			"status": {flags: map[string]flagKind{"wait": flagBool}, usage: "fast-cicd deploy status <deployment-id> [--wait] [--json]",
				run: runDeployStatus},
			"wait": {flags: map[string]flagKind{}, usage: "fast-cicd deploy wait <deployment-id> [--json]",
				run: runDeployWait},
			"diagnostics": {flags: map[string]flagKind{}, usage: "fast-cicd deploy diagnostics <deployment-id> [--json]",
				run: runDeployDiagnostics},
			"logs": {flags: map[string]flagKind{"tail": flagString}, usage: "fast-cicd deploy logs <deployment-id> [--tail N] [--json]",
				run: runDeployLogs},
			"pods": {flags: map[string]flagKind{}, usage: "fast-cicd deploy pods <deployment-id> [--json]", run: runDeployPods},
			"pod-logs": {flags: map[string]flagKind{"container": flagString, "previous": flagBool, "tail": flagString},
				usage: "fast-cicd deploy pod-logs <deployment-id> <pod> [--container <name>] [--previous] [--tail 500] [--json]",
				run:   runDeployPodLogs},
			"manifest": {flags: map[string]flagKind{"live": flagBool}, usage: "fast-cicd deploy manifest <deployment-id> [--live] [--json]",
				run: runDeployManifest},
			"rollback": {mutating: true, flags: map[string]flagKind{"target-revision": flagString, "apply": flagBool, "wait": flagBool},
				usage: "fast-cicd deploy rollback <deployment-id> [--target-revision N] [--apply] [--idempotency-key <key>] [--wait] [--json]",
				run:   runDeployRollback},
			"retry": {mutating: true, flags: map[string]flagKind{"apply": flagBool, "wait": flagBool},
				usage: "fast-cicd deploy retry <deployment-id> [--apply] [--idempotency-key <key>] [--wait] [--json]",
				run:   runDeployRetry},
		},
		"approval": {
			"list": {flags: map[string]flagKind{"project": flagString, "status": flagString},
				usage: "fast-cicd approval list --project <project-id> [--status PENDING|APPROVED|REJECTED|EXPIRED|CANCELED] [--json]",
				run:   runApprovalList},
			"cancel": {mutating: true, flags: map[string]flagKind{"project": flagString},
				usage: "fast-cicd approval cancel <approval-id> --project <project-id> [--idempotency-key <key>] [--json]",
				run:   runApprovalCancel},
		},
	}
}

func lookupCommand(noun, verb string) (commandSpec, bool) {
	verbs, ok := commandTree[noun]
	if !ok {
		return commandSpec{}, false
	}
	spec, ok := verbs[verb]
	return spec, ok
}

func (a *App) newCtx() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), a.cfg.Timeout)
}

func (a *App) do(ctx context.Context, method, path string, query url.Values, body any, idemKey string, stream bool) (*apiResponse, *CodedError) {
	headers := map[string]string{}
	if idemKey != "" {
		headers["Idempotency-Key"] = idemKey
	}
	ar, err := a.client.do(ctx, method, path, query, body, headers, stream)
	if err != nil {
		var ce *CodedError
		if e, ok := err.(*CodedError); ok {
			ce = e
		} else {
			ce = &CodedError{ExitCode: 1, Code: "UNKNOWN", Message: err.Error()}
		}
		return nil, ce
	}
	return ar, nil
}

func (a *App) doJSON(ctx context.Context, method, path string, query url.Values, body any, idemKey string) (any, Meta, *CodedError) {
	ar, ce := a.do(ctx, method, path, query, body, idemKey, false)
	if ce != nil {
		return nil, Meta{}, ce
	}
	data, err := decodeJSONBody(ar.Body)
	if err != nil {
		return nil, Meta{}, &CodedError{ExitCode: 9, Code: "INVALID_RESPONSE", Message: "服务端返回了非合法 JSON", RequestID: ar.RequestID}
	}
	return data, metaFrom(ar), nil
}

func (a *App) failUsage(msg string) int {
	return renderError(a.stdout, a.stderr, a.cfg.JSON, &CodedError{ExitCode: 2, Code: "USAGE", Message: msg})
}

func (a *App) failCoded(ce *CodedError) int {
	return renderError(a.stdout, a.stderr, a.cfg.JSON, ce)
}

func requirePos(pos []string, n int, usage string) *CodedError {
	if len(pos) < n {
		return &CodedError{ExitCode: 2, Code: "USAGE", Message: "缺少参数；用法: " + usage}
	}
	return nil
}

func requireFlag(v, name, usage string) *CodedError {
	if strings.TrimSpace(v) == "" {
		return &CodedError{ExitCode: 2, Code: "USAGE", Message: fmt.Sprintf("缺少 --%s；用法: %s", name, usage)}
	}
	return nil
}

// mergeSpecPatch 将局部 AppSpec 补丁合并到生成结果上：对象递归合并、数组与标量整体替换、null 删除字段。
func mergeSpecPatch(base, patch map[string]any) map[string]any {
	out := make(map[string]any, len(base)+len(patch))
	for k, v := range base {
		out[k] = v
	}
	for k, v := range patch {
		if v == nil {
			delete(out, k)
			continue
		}
		if pm, ok := v.(map[string]any); ok {
			if bm, ok := out[k].(map[string]any); ok {
				out[k] = mergeSpecPatch(bm, pm)
				continue
			}
		}
		out[k] = v
	}
	return out
}

// envOverrides 保存 --set-env / --unset-env 解析结果，按变量名合并，保留其余 env 与 Secret 引用。
type envOverrides struct {
	sets   []map[string]any
	unsets map[string]bool
}

func (o envOverrides) enabled() bool {
	return len(o.sets) > 0 || len(o.unsets) > 0
}

func (o envOverrides) note() string {
	names := map[string]bool{}
	for _, entry := range o.sets {
		if name := stringField(entry, "name"); name != "" {
			names[name] = true
		}
	}
	for name := range o.unsets {
		names[name] = true
	}
	list := make([]string, 0, len(names))
	for name := range names {
		list = append(list, name)
	}
	sort.Strings(list)
	return "更新环境变量: " + strings.Join(list, ", ")
}

func (o envOverrides) apply(spec map[string]any) {
	entries := make([]any, 0, len(o.sets)+8)
	if existing, ok := spec["env"].([]any); ok {
		for _, raw := range existing {
			entry := mapOf(raw)
			name := stringField(entry, "name")
			if name != "" && o.unsets[name] {
				continue
			}
			entries = append(entries, raw)
		}
	}
	for _, set := range o.sets {
		name := stringField(set, "name")
		replaced := false
		for i, raw := range entries {
			if stringField(mapOf(raw), "name") == name {
				entries[i] = set
				replaced = true
				break
			}
		}
		if !replaced {
			entries = append(entries, set)
		}
	}
	spec["env"] = entries
}

func parseEnvOverrides(setFlags, unsetFlags []string) (envOverrides, error) {
	o := envOverrides{unsets: map[string]bool{}}
	for _, raw := range unsetFlags {
		name := strings.TrimSpace(raw)
		if name == "" {
			return o, fmt.Errorf("--unset-env 需要非空变量名")
		}
		o.unsets[name] = true
	}
	index := map[string]int{}
	for _, raw := range setFlags {
		eq := strings.Index(raw, "=")
		if eq <= 0 {
			return o, fmt.Errorf("--set-env 格式应为 KEY=VALUE、KEY=@secret/NAME/KEY 或 KEY=@configmap/NAME/KEY")
		}
		name := strings.TrimSpace(raw[:eq])
		if name == "" {
			return o, fmt.Errorf("--set-env 的变量名不能为空")
		}
		if o.unsets[name] {
			return o, fmt.Errorf("变量 %s 不能同时出现在 --set-env 与 --unset-env 中", name)
		}
		value := raw[eq+1:]
		entry := map[string]any{"name": name}
		switch {
		case strings.HasPrefix(value, "@secret/"):
			ref, err := parseEnvRef(value, "@secret/")
			if err != nil {
				return o, err
			}
			entry["secret_ref"] = map[string]any{"name": ref[0], "key": ref[1]}
		case strings.HasPrefix(value, "@configmap/"):
			ref, err := parseEnvRef(value, "@configmap/")
			if err != nil {
				return o, err
			}
			entry["config_map_ref"] = map[string]any{"name": ref[0], "key": ref[1]}
		default:
			entry["value"] = value
		}
		if idx, ok := index[name]; ok {
			o.sets[idx] = entry
			continue
		}
		index[name] = len(o.sets)
		o.sets = append(o.sets, entry)
	}
	return o, nil
}

func parseEnvRef(raw, prefix string) ([2]string, error) {
	var zero [2]string
	rest := strings.TrimPrefix(raw, prefix)
	parts := strings.Split(rest, "/")
	if len(parts) != 2 || strings.TrimSpace(parts[0]) == "" || strings.TrimSpace(parts[1]) == "" {
		return zero, fmt.Errorf("--set-env 引用格式应为 %sNAME/KEY", prefix)
	}
	return [2]string{strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1])}, nil
}

func mapOf(v any) map[string]any {
	m, _ := v.(map[string]any)
	if m == nil {
		return map[string]any{}
	}
	return m
}

// entityOf 提取接口响应中的实体对象，兼容实体直接返回或包裹在 key 字段下的两种响应形态。
func entityOf(v any, key string) map[string]any {
	m := mapOf(v)
	if nested, ok := m[key].(map[string]any); ok {
		return nested
	}
	return m
}

func itemsOf(v any) []any {
	items, _ := mapOf(v)["items"].([]any)
	return items
}

func anyItems(v any) []any {
	items, _ := v.([]any)
	return items
}

// resolveLatestBuildID 在未显式传 --build 时解析默认构建：
// 传了 --artifact 就反查所属构建，否则使用最近一次成功构建。
func (a *App) resolveLatestBuildID(ctx context.Context, base, artifactID string) (string, *CodedError) {
	if artifactID != "" {
		data, _, ce := a.doJSON(ctx, http.MethodGet, base+"/images", nil, nil, "")
		if ce != nil {
			return "", ce
		}
		for _, raw := range itemsOf(data) {
			item := mapOf(raw)
			if stringField(item, "id") != artifactID {
				continue
			}
			if bid := stringField(item, "build_id"); bid != "" {
				return bid, nil
			}
		}
		return "", &CodedError{ExitCode: 2, Code: "BUILD_NOT_FOUND", Message: "未找到 artifact " + artifactID + " 对应的构建，请显式传 --build"}
	}
	data, _, ce := a.doJSON(ctx, http.MethodGet, base+"/builds", url.Values{"status": {"SUCCEEDED"}, "limit": {"1"}}, nil, "")
	if ce != nil {
		return "", ce
	}
	items := itemsOf(data)
	if len(items) > 0 {
		if bid := stringField(mapOf(items[0]), "id"); bid != "" {
			return bid, nil
		}
	}
	return "", &CodedError{ExitCode: 2, Code: "BUILD_NOT_FOUND", Message: "未找到成功构建，请先执行 fast-cicd build trigger 或显式传 --build"}
}

func stringField(m map[string]any, keys ...string) string {
	for _, k := range keys {
		switch v := m[k].(type) {
		case string:
			if v != "" {
				return v
			}
		case float64:
			return fmt.Sprintf("%v", v)
		case bool:
			return fmt.Sprintf("%t", v)
		}
	}
	return ""
}

func (a *App) listSpaces(ctx context.Context) ([]any, Meta, *CodedError) {
	data, meta, ce := a.doJSON(ctx, http.MethodGet, "/spaces", nil, nil, "")
	if ce != nil {
		return nil, Meta{}, ce
	}
	return itemsOf(data), meta, nil
}

// resolveSpaceForProject 通过 /spaces 与空间项目列表解析项目所属空间。
func (a *App) resolveSpaceForProject(ctx context.Context, pid string) (string, Meta, *CodedError) {
	spaces, meta, ce := a.listSpaces(ctx)
	if ce != nil {
		return "", Meta{}, ce
	}
	for _, raw := range spaces {
		sp := mapOf(raw)
		sid := stringField(sp, "id", "space_id")
		if sid == "" {
			if nested, ok := sp["space"].(map[string]any); ok {
				sid = stringField(nested, "id")
			}
		}
		if sid == "" {
			continue
		}
		projectsData, pmeta, pce := a.doJSON(ctx, http.MethodGet, "/spaces/"+url.PathEscape(sid)+"/projects", nil, nil, "")
		if pce != nil {
			if pce.ExitCode == 4 || pce.ExitCode == 5 {
				continue
			}
			return "", Meta{}, pce
		}
		for _, praw := range itemsOf(projectsData) {
			if stringField(mapOf(praw), "id") == pid {
				return sid, pmeta, nil
			}
		}
	}
	return "", Meta{}, &CodedError{ExitCode: 5, Code: "NOT_FOUND", Message: "资源不存在", RequestID: meta.RequestID}
}

func (a *App) resolveProjectPaths(ctx context.Context, pid string) (sid string, base string, meta Meta, ce *CodedError) {
	sid, meta, ce = a.resolveSpaceForProject(ctx, pid)
	if ce != nil {
		return "", "", Meta{}, ce
	}
	return sid, "/spaces/" + url.PathEscape(sid) + "/projects/" + url.PathEscape(pid), meta, nil
}

// ---- auth ----

func runAuthWhoami(a *App, _ *Flags, _ []string, _ func(bool) (string, error)) int {
	ctx, cancel := a.newCtx()
	defer cancel()
	data, meta, ce := a.doJSON(ctx, http.MethodGet, "/agent/me", nil, nil, "")
	if ce != nil {
		return a.failCoded(ce)
	}
	m := mapOf(data)
	principal := mapOf(m["principal"])
	tokenID := stringField(principal, "token_id")
	return a.emitOK(data, meta, func() {
		fmt.Fprintf(a.stdout, "token_id: %s\n", tokenID)
		fmt.Fprintf(a.stdout, "token_name: %s\n", stringField(principal, "token_name"))
		fmt.Fprintf(a.stdout, "space_id: %s\n", stringField(principal, "space_id"))
		fmt.Fprintf(a.stdout, "role_id: %s\n", stringField(principal, "role_id"))
		fmt.Fprintf(a.stdout, "scopes: %s\n", joinAny(principal["scopes"]))
		fmt.Fprintf(a.stdout, "project_ids: %s\n", joinAny(principal["project_ids"]))
		fmt.Fprintf(a.stdout, "environment_names: %s\n", joinAny(principal["environment_names"]))
		if exp := stringField(principal, "expires_at"); exp != "" {
			fmt.Fprintf(a.stdout, "expires_at: %s\n", exp)
		}
	}, tokenID)
}

func joinAny(v any) string {
	arr, _ := v.([]any)
	parts := make([]string, 0, len(arr))
	for _, it := range arr {
		if s, ok := it.(string); ok {
			parts = append(parts, s)
		}
	}
	if len(parts) == 0 {
		return "(all)"
	}
	return strings.Join(parts, ",")
}

// ---- project ----

func runProjectList(a *App, _ *Flags, _ []string, _ func(bool) (string, error)) int {
	ctx, cancel := a.newCtx()
	defer cancel()
	spaces, meta, ce := a.listSpaces(ctx)
	if ce != nil {
		return a.failCoded(ce)
	}
	all := []any{}
	for _, raw := range spaces {
		sp := mapOf(raw)
		sid := stringField(sp, "id")
		if sid == "" {
			continue
		}
		data, _, pce := a.doJSON(ctx, http.MethodGet, "/spaces/"+url.PathEscape(sid)+"/projects", nil, nil, "")
		if pce != nil {
			if pce.ExitCode == 4 || pce.ExitCode == 5 {
				continue
			}
			return a.failCoded(pce)
		}
		all = append(all, itemsOf(data)...)
	}
	out := map[string]any{"items": all}
	return a.emitOK(out, meta, func() {
		for _, raw := range all {
			p := mapOf(raw)
			fmt.Fprintf(a.stdout, "%s\t%s\n", stringField(p, "id"), stringField(p, "name"))
		}
	}, "")
}

func runProjectGet(a *App, _ *Flags, pos []string, _ func(bool) (string, error)) int {
	if ce := requirePos(pos, 1, "fast-cicd project get <project-id>"); ce != nil {
		return a.failCoded(ce)
	}
	ctx, cancel := a.newCtx()
	defer cancel()
	_, base, _, ce := a.resolveProjectPaths(ctx, pos[0])
	if ce != nil {
		return a.failCoded(ce)
	}
	data, meta, ce := a.doJSON(ctx, http.MethodGet, base, nil, nil, "")
	if ce != nil {
		return a.failCoded(ce)
	}
	return a.emitOK(data, meta, nil, stringField(entityOf(data, "project"), "id"))
}

func runProjectEnvs(a *App, _ *Flags, pos []string, _ func(bool) (string, error)) int {
	if ce := requirePos(pos, 1, "fast-cicd project envs <project-id>"); ce != nil {
		return a.failCoded(ce)
	}
	ctx, cancel := a.newCtx()
	defer cancel()
	_, base, _, ce := a.resolveProjectPaths(ctx, pos[0])
	if ce != nil {
		return a.failCoded(ce)
	}
	data, meta, ce := a.doJSON(ctx, http.MethodGet, base+"/environments", nil, nil, "")
	if ce != nil {
		return a.failCoded(ce)
	}
	return a.emitOK(data, meta, nil, "")
}

func runProjectImages(a *App, _ *Flags, pos []string, _ func(bool) (string, error)) int {
	if ce := requirePos(pos, 1, "fast-cicd project images <project-id>"); ce != nil {
		return a.failCoded(ce)
	}
	ctx, cancel := a.newCtx()
	defer cancel()
	_, base, _, ce := a.resolveProjectPaths(ctx, pos[0])
	if ce != nil {
		return a.failCoded(ce)
	}
	data, meta, ce := a.doJSON(ctx, http.MethodGet, base+"/images", nil, nil, "")
	if ce != nil {
		return a.failCoded(ce)
	}
	return a.emitOK(data, meta, nil, "")
}

// ---- build ----

func runBuildList(a *App, f *Flags, pos []string, _ func(bool) (string, error)) int {
	if ce := requirePos(pos, 1, "fast-cicd build list <project-id>"); ce != nil {
		return a.failCoded(ce)
	}
	limit, err := f.Int("limit", 0)
	if err != nil {
		return a.failUsage(err.Error())
	}
	ctx, cancel := a.newCtx()
	defer cancel()
	_, base, _, ce := a.resolveProjectPaths(ctx, pos[0])
	if ce != nil {
		return a.failCoded(ce)
	}
	q := url.Values{}
	if limit > 0 {
		q.Set("limit", fmt.Sprintf("%d", limit))
	}
	for _, k := range []string{"cursor", "ref", "status"} {
		if v := f.String(k); v != "" {
			q.Set(k, v)
		}
	}
	data, meta, ce := a.doJSON(ctx, http.MethodGet, base+"/builds", q, nil, "")
	if ce != nil {
		return a.failCoded(ce)
	}
	return a.emitOK(data, meta, func() {
		for _, raw := range itemsOf(data) {
			b := mapOf(raw)
			fmt.Fprintf(a.stdout, "%s\t%s\t%s\t%s\n", stringField(b, "id"), stringField(b, "status"), stringField(b, "ref"), stringField(b, "commit_sha"))
		}
	}, "")
}

func runBuildTrigger(a *App, f *Flags, _ []string, idem func(bool) (string, error)) int {
	pid := f.String("project")
	if ce := requireFlag(pid, "project", "fast-cicd build trigger --project <project-id> --ref <ref>"); ce != nil {
		return a.failCoded(ce)
	}
	ref := f.String("ref")
	if ce := requireFlag(ref, "ref", "fast-cicd build trigger --project <project-id> --ref <ref>"); ce != nil {
		return a.failCoded(ce)
	}
	ctx, cancel := a.newCtx()
	defer cancel()
	_, base, _, ce := a.resolveProjectPaths(ctx, pid)
	if ce != nil {
		return a.failCoded(ce)
	}
	body := map[string]any{"ref": ref}
	if v := f.String("image-repo"); v != "" {
		body["image_repository"] = v
	}
	if v := f.String("credential"); v != "" {
		body["registry_credential_id"] = v
	}
	if v := f.Multi("dockerfile"); len(v) > 0 {
		body["dockerfile_paths"] = v
	}
	if v := f.Multi("tag"); len(v) > 0 {
		body["tags"] = v
	}
	if raw := f.Multi("build-arg"); len(raw) > 0 {
		args := map[string]string{}
		for _, kv := range raw {
			k, v, ok := strings.Cut(kv, "=")
			if !ok || strings.TrimSpace(k) == "" {
				return a.failUsage("--build-arg 需要 KEY=VALUE 格式")
			}
			args[k] = v
		}
		body["build_args"] = args
	}
	key, err := idem(true)
	if err != nil {
		return a.failUsage(err.Error())
	}
	data, meta, ce := a.doJSON(ctx, http.MethodPost, base+"/builds", nil, body, key)
	if ce != nil {
		return a.failCoded(ce)
	}
	build := entityOf(data, "build")
	if f.Bool("wait") {
		id := stringField(build, "id")
		if id == "" {
			return a.emitTaskFailure("INVALID_RESPONSE", "触发响应缺少 build id", nil, meta)
		}
		final, fmeta, fce := a.waitBuild(ctx, id)
		if fce != nil {
			return a.failCoded(fce)
		}
		return a.emitBuildWaitResult(id, final, fmeta)
	}
	return a.emitOK(data, meta, nil, stringField(build, "id"))
}

func (a *App) emitBuildWaitResult(id string, final any, meta Meta) int {
	status := stringField(entityOf(final, "build"), "status")
	if status != "SUCCEEDED" {
		return a.emitTaskFailure("BUILD_FAILED", "构建未成功: "+status, []string{"status=" + status, "build_id=" + id}, meta)
	}
	return a.emitOK(final, meta, nil, id)
}

func (a *App) waitBuild(ctx context.Context, id string) (any, Meta, *CodedError) {
	for {
		data, meta, ce := a.doJSON(ctx, http.MethodGet, "/builds/"+url.PathEscape(id), nil, nil, "")
		if ce != nil {
			return nil, Meta{}, ce
		}
		switch stringField(entityOf(data, "build"), "status") {
		case "SUCCEEDED", "FAILED", "TIMEOUT", "CANCELED":
			return data, meta, nil
		}
		if !sleepCtx(ctx, waitPollInterval) {
			return nil, Meta{}, &CodedError{ExitCode: 9, Code: "TIMEOUT", Message: "等待构建终态超时"}
		}
	}
}

func runBuildWait(a *App, _ *Flags, pos []string, _ func(bool) (string, error)) int {
	if ce := requirePos(pos, 1, "fast-cicd build wait <build-id>"); ce != nil {
		return a.failCoded(ce)
	}
	ctx, cancel := a.newCtx()
	defer cancel()
	final, meta, ce := a.waitBuild(ctx, pos[0])
	if ce != nil {
		return a.failCoded(ce)
	}
	return a.emitBuildWaitResult(pos[0], final, meta)
}

func runBuildGet(a *App, _ *Flags, pos []string, _ func(bool) (string, error)) int {
	if ce := requirePos(pos, 1, "fast-cicd build get <build-id>"); ce != nil {
		return a.failCoded(ce)
	}
	ctx, cancel := a.newCtx()
	defer cancel()
	data, meta, ce := a.doJSON(ctx, http.MethodGet, "/builds/"+url.PathEscape(pos[0]), nil, nil, "")
	if ce != nil {
		return a.failCoded(ce)
	}
	return a.emitOK(data, meta, nil, stringField(entityOf(data, "build"), "id"))
}

func runBuildLogs(a *App, f *Flags, pos []string, _ func(bool) (string, error)) int {
	if ce := requirePos(pos, 1, "fast-cicd build logs <build-id>"); ce != nil {
		return a.failCoded(ce)
	}
	tail, err := f.Int("tail", 0)
	if err != nil {
		return a.failUsage(err.Error())
	}
	ctx, cancel := a.newCtx()
	defer cancel()
	ar, ce := a.do(ctx, http.MethodGet, "/builds/"+url.PathEscape(pos[0])+"/logs", nil, nil, "", true)
	if ce != nil {
		return a.failCoded(ce)
	}
	lines := []string{}
	_ = readSSE(bytes.NewReader(ar.Body), func(ev sseEvent) error {
		if ev.Event == "done" {
			return nil
		}
		if ev.Event == "" && ev.Data != "" {
			text := strings.ReplaceAll(ev.Data, `\n`, "\n")
			lines = append(lines, strings.Split(text, "\n")...)
		}
		return nil
	})
	if tail > 0 && len(lines) > tail {
		lines = lines[len(lines)-tail:]
	}
	logs := strings.Join(lines, "\n")
	if logs != "" {
		logs += "\n"
	}
	meta := metaFrom(ar)
	if a.cfg.JSON || a.cfg.Quiet {
		return a.emitOK(map[string]any{"logs": logs}, meta, nil, "")
	}
	fmt.Fprint(a.stdout, logs)
	return 0
}

func runBuildCancel(a *App, _ *Flags, pos []string, idem func(bool) (string, error)) int {
	if ce := requirePos(pos, 1, "fast-cicd build cancel <build-id>"); ce != nil {
		return a.failCoded(ce)
	}
	ctx, cancel := a.newCtx()
	defer cancel()
	key, err := idem(true)
	if err != nil {
		return a.failUsage(err.Error())
	}
	data, meta, ce := a.doJSON(ctx, http.MethodPost, "/builds/"+url.PathEscape(pos[0])+"/cancel", nil, map[string]any{}, key)
	if ce != nil {
		return a.failCoded(ce)
	}
	return a.emitOK(data, meta, nil, stringField(entityOf(data, "build"), "id"))
}

// ---- deploy ----

func runDeployPlan(a *App, f *Flags, _ []string, idem func(bool) (string, error)) int {
	usage := "fast-cicd deploy plan --project <project-id> --environment <env> [--build <build-id>]"
	pid := f.String("project")
	if ce := requireFlag(pid, "project", usage); ce != nil {
		return a.failCoded(ce)
	}
	env := f.String("environment")
	if ce := requireFlag(env, "environment", usage); ce != nil {
		return a.failCoded(ce)
	}
	envOverrides, oerr := parseEnvOverrides(f.Multi("set-env"), f.Multi("unset-env"))
	if oerr != nil {
		return a.failUsage(oerr.Error())
	}
	ctx, cancel := a.newCtx()
	defer cancel()
	_, base, _, ce := a.resolveProjectPaths(ctx, pid)
	if ce != nil {
		return a.failCoded(ce)
	}
	buildID := f.String("build")
	artifactID := f.String("artifact")
	if buildID == "" {
		var resolveErr *CodedError
		buildID, resolveErr = a.resolveLatestBuildID(ctx, base, artifactID)
		if resolveErr != nil {
			return a.failCoded(resolveErr)
		}
	}
	genBody := map[string]any{
		"build_id":    buildID,
		"environment": env,
	}
	if artifactID != "" {
		genBody["artifact_id"] = artifactID
	}
	if v := f.String("ingress-host"); v != "" {
		genBody["ingress_host"] = v
	}
	if v := f.String("ai-provider"); v != "" {
		genBody["ai_provider"] = v
	}
	if f.IsSet("sync-cluster") {
		genBody["sync_cluster"] = f.Bool("sync-cluster")
	}
	key1, err := idem(true)
	if err != nil {
		return a.failUsage(err.Error())
	}
	genData, meta, ce := a.doJSON(ctx, http.MethodPost, base+"/specs/generate", nil, genBody, key1)
	if ce != nil {
		return a.failCoded(ce)
	}
	specID := stringField(mapOf(mapOf(genData)["spec"]), "id")
	if specID == "" {
		specID = stringField(mapOf(genData), "spec_id")
	}
	if specID == "" {
		return a.emitTaskFailure("INVALID_RESPONSE", "生成 spec 响应缺少 spec id", nil, meta)
	}
	specFile := f.String("spec-file")
	if specFile != "" || envOverrides.enabled() {
		baseSpec := mapOf(mapOf(mapOf(genData)["spec"])["app_spec"])
		if len(baseSpec) == 0 {
			return a.emitTaskFailure("INVALID_RESPONSE", "生成 spec 响应缺少 app_spec，无法应用修改", nil, meta)
		}
		merged := baseSpec
		note := ""
		if specFile != "" {
			raw, rerr := os.ReadFile(filepath.Clean(specFile))
			if rerr != nil {
				return a.failUsage("读取 --spec-file 失败: " + rerr.Error())
			}
			var patchObj map[string]any
			if jerr := json.Unmarshal(raw, &patchObj); jerr != nil {
				return a.failUsage("--spec-file 必须是合法 JSON 对象")
			}
			// --spec-file 允许只写要修改的字段（如 config_maps / secrets / env_from / env），
			// 在刚生成的完整 AppSpec 上做合并补丁，避免覆盖新构建产物或丢失其他配置。
			patchSpec := patchObj
			if inner, ok := patchObj["app_spec"]; ok {
				if m, ok := inner.(map[string]any); ok {
					patchSpec = m
				} else {
					return a.failUsage("--spec-file 的 app_spec 必须是 JSON 对象")
				}
				if rawNote, ok := patchObj["note"]; ok {
					note, _ = rawNote.(string)
				}
			}
			merged = mergeSpecPatch(baseSpec, patchSpec)
		}
		if envOverrides.enabled() {
			envOverrides.apply(merged)
			if note == "" {
				note = envOverrides.note()
			}
		}
		patchBody := map[string]any{"app_spec": merged}
		if note != "" {
			patchBody["note"] = note
		}
		key2, _ := idem(true)
		patchData, pmeta, pce := a.doJSON(ctx, http.MethodPatch, "/specs/"+url.PathEscape(specID), nil, patchBody, key2)
		if pce != nil {
			return a.failCoded(pce)
		}
		meta = pmeta
		if newID := stringField(mapOf(mapOf(patchData)["spec"]), "id"); newID != "" {
			specID = newID
		}
	}
	confirmBody := map[string]any{}
	if v := f.String("ingress-host"); v != "" {
		confirmBody["ingress_host"] = v
	}
	key3, _ := idem(true)
	planData, pmeta, pce := a.doJSON(ctx, http.MethodPost, "/specs/"+url.PathEscape(specID)+"/confirm", nil, confirmBody, key3)
	if pce != nil {
		return a.failCoded(pce)
	}
	planHash := stringField(mapOf(mapOf(planData)["plan"]), "plan_hash")
	return a.emitOK(planData, pmeta, func() {
		fmt.Fprintf(a.stdout, "plan_hash: %s\n", planHash)
		for _, raw := range anyItems(mapOf(planData)["plan_warnings"]) {
			w := mapOf(raw)
			fmt.Fprintf(a.stdout, "plan_warning: %s %s\n", stringField(w, "code"), stringField(w, "message"))
		}
		if manifest := stringField(mapOf(planData), "manifest"); manifest != "" {
			fmt.Fprintln(a.stdout, manifest)
		}
	}, planHash)
}

func runDeployShowPlan(a *App, _ *Flags, pos []string, _ func(bool) (string, error)) int {
	if ce := requirePos(pos, 1, "fast-cicd deploy show-plan <plan-hash>"); ce != nil {
		return a.failCoded(ce)
	}
	ctx, cancel := a.newCtx()
	defer cancel()
	data, meta, ce := a.doJSON(ctx, http.MethodGet, "/plans/"+url.PathEscape(pos[0]), nil, nil, "")
	if ce != nil {
		return a.failCoded(ce)
	}
	return a.emitOK(data, meta, nil, stringField(mapOf(mapOf(data)["plan"]), "plan_hash"))
}

func runDeployDiff(a *App, _ *Flags, pos []string, _ func(bool) (string, error)) int {
	if ce := requirePos(pos, 1, "fast-cicd deploy diff <plan-hash>"); ce != nil {
		return a.failCoded(ce)
	}
	ctx, cancel := a.newCtx()
	defer cancel()
	ar, ce := a.do(ctx, http.MethodGet, "/plans/"+url.PathEscape(pos[0])+"/manifest", nil, nil, "", false)
	if ce != nil {
		return a.failCoded(ce)
	}
	text := string(ar.Body)
	out := map[string]any{"manifest": text}
	return a.emitOK(out, metaFrom(ar), func() { fmt.Fprint(a.stdout, text) }, "")
}

func runDeployApply(a *App, f *Flags, pos []string, idem func(bool) (string, error)) int {
	if ce := requirePos(pos, 1, "fast-cicd deploy apply <plan-hash> --apply"); ce != nil {
		return a.failCoded(ce)
	}
	planHash := pos[0]
	ctx, cancel := a.newCtx()
	defer cancel()
	if !f.Bool("apply") {
		data, meta, ce := a.doJSON(ctx, http.MethodGet, "/plans/"+url.PathEscape(planHash), nil, nil, "")
		if ce != nil {
			return a.failCoded(ce)
		}
		fmt.Fprintln(a.stderr, "未传 --apply，仅预览 plan；不会创建部署")
		return a.emitOK(data, meta, nil, stringField(mapOf(mapOf(data)["plan"]), "plan_hash"))
	}
	key, err := idem(true)
	if err != nil {
		return a.failUsage(err.Error())
	}
	data, meta, ce := a.doJSON(ctx, http.MethodPost, "/plans/"+url.PathEscape(planHash)+"/deploy", nil, map[string]any{}, key)
	if ce != nil {
		return a.failCoded(ce)
	}
	return a.handleDeploymentAction(ctx, data, meta, f.Bool("wait"))
}

// handleDeploymentAction 统一处理部署类写响应：pending_approval → 10；可等待 → 轮询部署终态。
func (a *App) handleDeploymentAction(ctx context.Context, data any, meta Meta, wait bool) int {
	m := mapOf(data)
	if stringField(m, "status") == "pending_approval" {
		return a.emitPendingApproval(data, meta)
	}
	dep := entityOf(data, "deployment")
	depID := stringField(dep, "id")
	if !wait {
		return a.emitOK(data, meta, nil, depID)
	}
	if depID == "" {
		return a.emitTaskFailure("INVALID_RESPONSE", "响应缺少 deployment id，无法等待部署完成", nil, meta)
	}
	final, fmeta, fce := a.waitDeployment(ctx, depID)
	if fce != nil {
		return a.failCoded(fce)
	}
	finalDep := entityOf(final, "deployment")
	status := stringField(finalDep, "status")
	if status != "SUCCEEDED" {
		return a.emitTaskFailure("DEPLOYMENT_FAILED", "部署未成功: "+status, []string{"status=" + status, "deployment_id=" + depID}, fmeta)
	}
	out := map[string]any{"deployment": finalDep}
	if plan, ok := m["plan"]; ok {
		out["plan"] = plan
	}
	if approval, ok := m["approval"]; ok {
		out["approval"] = approval
	}
	return a.emitOK(out, fmeta, nil, depID)
}

func (a *App) waitDeployment(ctx context.Context, id string) (any, Meta, *CodedError) {
	for {
		// 契约映射要求 --wait 轮询 getDeploymentStatus；该接口用于观测进度，最终终态以部署详情为准。
		_, _, _ = a.doJSON(ctx, http.MethodGet, "/deployments/"+url.PathEscape(id)+"/status", nil, nil, "")
		data, meta, ce := a.doJSON(ctx, http.MethodGet, "/deployments/"+url.PathEscape(id), nil, nil, "")
		if ce != nil {
			return nil, Meta{}, ce
		}
		switch stringField(entityOf(data, "deployment"), "status") {
		case "SUCCEEDED", "FAILED", "ROLLED_BACK", "CANCELED":
			return data, meta, nil
		}
		if !sleepCtx(ctx, waitPollInterval) {
			return nil, Meta{}, &CodedError{ExitCode: 9, Code: "TIMEOUT", Message: "等待部署终态超时"}
		}
	}
}

func (a *App) emitDeploymentWaitResult(id string, final any, meta Meta) int {
	dep := entityOf(final, "deployment")
	status := stringField(dep, "status")
	if status != "SUCCEEDED" {
		return a.emitTaskFailure("DEPLOYMENT_FAILED", "部署未成功: "+status, []string{"status=" + status, "deployment_id=" + id}, meta)
	}
	return a.emitOK(map[string]any{"deployment": dep}, meta, nil, id)
}

func runDeployPromote(a *App, f *Flags, _ []string, idem func(bool) (string, error)) int {
	usage := "fast-cicd deploy promote --project <project-id> --to <env> [--from-deployment <deployment-id>] [--apply]"
	pid := f.String("project")
	if ce := requireFlag(pid, "project", usage); ce != nil {
		return a.failCoded(ce)
	}
	to := f.String("to")
	if ce := requireFlag(to, "to", usage); ce != nil {
		return a.failCoded(ce)
	}
	ctx, cancel := a.newCtx()
	defer cancel()
	_, base, _, ce := a.resolveProjectPaths(ctx, pid)
	if ce != nil {
		return a.failCoded(ce)
	}
	body := map[string]any{
		"from_deployment_id": f.String("from-deployment"),
		"apply":              f.Bool("apply"),
	}
	if v := f.String("ingress-host"); v != "" {
		body["ingress_host"] = v
	}
	key, err := idem(true)
	if err != nil {
		return a.failUsage(err.Error())
	}
	data, meta, ce := a.doJSON(ctx, http.MethodPost, base+"/environments/"+url.PathEscape(to)+"/promote", nil, body, key)
	if ce != nil {
		return a.failCoded(ce)
	}
	if !f.Bool("apply") {
		planHash := stringField(mapOf(mapOf(data)["plan"]), "plan_hash")
		return a.emitOK(data, meta, nil, planHash)
	}
	return a.handleDeploymentAction(ctx, data, meta, f.Bool("wait"))
}

func runDeployList(a *App, f *Flags, pos []string, _ func(bool) (string, error)) int {
	if ce := requirePos(pos, 1, "fast-cicd deploy list <project-id>"); ce != nil {
		return a.failCoded(ce)
	}
	limit, err := f.Int("limit", 0)
	if err != nil {
		return a.failUsage(err.Error())
	}
	ctx, cancel := a.newCtx()
	defer cancel()
	_, base, _, ce := a.resolveProjectPaths(ctx, pos[0])
	if ce != nil {
		return a.failCoded(ce)
	}
	q := url.Values{}
	if limit > 0 {
		q.Set("limit", fmt.Sprintf("%d", limit))
	}
	for _, k := range []string{"environment", "status", "cursor"} {
		if v := f.String(k); v != "" {
			q.Set(k, v)
		}
	}
	data, meta, ce := a.doJSON(ctx, http.MethodGet, base+"/deployments", q, nil, "")
	if ce != nil {
		return a.failCoded(ce)
	}
	return a.emitOK(data, meta, func() {
		for _, raw := range itemsOf(data) {
			d := mapOf(raw)
			fmt.Fprintf(a.stdout, "%s\t%s\t%s\t%s\n", stringField(d, "id"), stringField(d, "status"), stringField(d, "environment"), stringField(d, "revision"))
		}
	}, "")
}

func runDeployGet(a *App, _ *Flags, pos []string, _ func(bool) (string, error)) int {
	if ce := requirePos(pos, 1, "fast-cicd deploy get <deployment-id>"); ce != nil {
		return a.failCoded(ce)
	}
	ctx, cancel := a.newCtx()
	defer cancel()
	data, meta, ce := a.doJSON(ctx, http.MethodGet, "/deployments/"+url.PathEscape(pos[0]), nil, nil, "")
	if ce != nil {
		return a.failCoded(ce)
	}
	return a.emitOK(data, meta, nil, stringField(entityOf(data, "deployment"), "id"))
}

func runDeployWait(a *App, _ *Flags, pos []string, _ func(bool) (string, error)) int {
	if ce := requirePos(pos, 1, "fast-cicd deploy wait <deployment-id>"); ce != nil {
		return a.failCoded(ce)
	}
	ctx, cancel := a.newCtx()
	defer cancel()
	final, meta, ce := a.waitDeployment(ctx, pos[0])
	if ce != nil {
		return a.failCoded(ce)
	}
	return a.emitDeploymentWaitResult(pos[0], final, meta)
}

func runDeployStatus(a *App, f *Flags, pos []string, _ func(bool) (string, error)) int {
	if ce := requirePos(pos, 1, "fast-cicd deploy status <deployment-id>"); ce != nil {
		return a.failCoded(ce)
	}
	ctx, cancel := a.newCtx()
	defer cancel()
	if f.Bool("wait") {
		final, meta, ce := a.waitDeployment(ctx, pos[0])
		if ce != nil {
			return a.failCoded(ce)
		}
		status := stringField(entityOf(final, "deployment"), "status")
		if status != "SUCCEEDED" {
			return a.emitTaskFailure("DEPLOYMENT_FAILED", "部署未成功: "+status, []string{"status=" + status, "deployment_id=" + pos[0]}, meta)
		}
	}
	data, meta, ce := a.doJSON(ctx, http.MethodGet, "/deployments/"+url.PathEscape(pos[0])+"/status", nil, nil, "")
	if ce != nil {
		return a.failCoded(ce)
	}
	return a.emitOK(data, meta, nil, "")
}

func runDeployDiagnostics(a *App, _ *Flags, pos []string, _ func(bool) (string, error)) int {
	if ce := requirePos(pos, 1, "fast-cicd deploy diagnostics <deployment-id>"); ce != nil {
		return a.failCoded(ce)
	}
	ctx, cancel := a.newCtx()
	defer cancel()
	data, meta, ce := a.doJSON(ctx, http.MethodGet, "/deployments/"+url.PathEscape(pos[0])+"/diagnostics", nil, nil, "")
	if ce != nil {
		return a.failCoded(ce)
	}
	return a.emitOK(data, meta, nil, "")
}

func runDeployLogs(a *App, f *Flags, pos []string, _ func(bool) (string, error)) int {
	if ce := requirePos(pos, 1, "fast-cicd deploy logs <deployment-id>"); ce != nil {
		return a.failCoded(ce)
	}
	tail, err := f.Int("tail", 0)
	if err != nil {
		return a.failUsage(err.Error())
	}
	ctx, cancel := a.newCtx()
	defer cancel()
	ar, ce := a.do(ctx, http.MethodGet, "/deployments/"+url.PathEscape(pos[0])+"/logs", nil, nil, "", true)
	if ce != nil {
		return a.failCoded(ce)
	}
	lines := []string{}
	_ = readSSE(bytes.NewReader(ar.Body), func(ev sseEvent) error {
		if ev.Event == "done" || ev.Data == "" || ev.Data == "{}" {
			return nil
		}
		var obj map[string]any
		if err := json.Unmarshal([]byte(ev.Data), &obj); err == nil {
			phase := stringField(obj, "phase")
			if phase == "" {
				phase = ev.Event
			}
			msg := stringField(obj, "message")
			created := stringField(obj, "created_at")
			if created != "" {
				lines = append(lines, fmt.Sprintf("[%s] %s: %s", created, phase, msg))
			} else {
				lines = append(lines, fmt.Sprintf("[%s] %s", phase, msg))
			}
		} else {
			lines = append(lines, ev.Data)
		}
		return nil
	})
	if tail > 0 && len(lines) > tail {
		lines = lines[len(lines)-tail:]
	}
	logs := strings.Join(lines, "\n")
	if logs != "" {
		logs += "\n"
	}
	meta := metaFrom(ar)
	if a.cfg.JSON || a.cfg.Quiet {
		return a.emitOK(map[string]any{"logs": logs}, meta, nil, "")
	}
	fmt.Fprint(a.stdout, logs)
	return 0
}

func runDeployPods(a *App, _ *Flags, pos []string, _ func(bool) (string, error)) int {
	if ce := requirePos(pos, 1, "fast-cicd deploy pods <deployment-id>"); ce != nil {
		return a.failCoded(ce)
	}
	ctx, cancel := a.newCtx()
	defer cancel()
	data, meta, ce := a.doJSON(ctx, http.MethodGet, "/deployments/"+url.PathEscape(pos[0])+"/status", nil, nil, "")
	if ce != nil {
		return a.failCoded(ce)
	}
	status := mapOf(mapOf(data)["status"])
	pods := status["pods"]
	if pods == nil {
		pods = []any{}
	}
	out := map[string]any{"pods": pods}
	return a.emitOK(out, meta, func() {
		arr, _ := pods.([]any)
		for _, raw := range arr {
			p := mapOf(raw)
			fmt.Fprintf(a.stdout, "%s\t%s\t%s\n", stringField(p, "name"), stringField(p, "phase"), stringField(p, "ready"))
		}
	}, "")
}

func runDeployPodLogs(a *App, f *Flags, pos []string, _ func(bool) (string, error)) int {
	if ce := requirePos(pos, 2, "fast-cicd deploy pod-logs <deployment-id> <pod>"); ce != nil {
		return a.failCoded(ce)
	}
	tail, err := f.Int("tail", 500)
	if err != nil {
		return a.failUsage(err.Error())
	}
	ctx, cancel := a.newCtx()
	defer cancel()
	q := url.Values{}
	if tail >= 0 {
		q.Set("tail", fmt.Sprintf("%d", tail))
	}
	if v := f.String("container"); v != "" {
		q.Set("container", v)
	}
	if f.Bool("previous") {
		q.Set("previous", "true")
	}
	ar, ce := a.do(ctx, http.MethodGet, "/deployments/"+url.PathEscape(pos[0])+"/pods/"+url.PathEscape(pos[1])+"/logs", q, nil, "", false)
	if ce != nil {
		return a.failCoded(ce)
	}
	text := string(ar.Body)
	meta := metaFrom(ar)
	if a.cfg.JSON || a.cfg.Quiet {
		return a.emitOK(map[string]any{"logs": text}, meta, nil, "")
	}
	fmt.Fprint(a.stdout, text)
	return 0
}

func runDeployManifest(a *App, f *Flags, pos []string, _ func(bool) (string, error)) int {
	if ce := requirePos(pos, 1, "fast-cicd deploy manifest <deployment-id>"); ce != nil {
		return a.failCoded(ce)
	}
	ctx, cancel := a.newCtx()
	defer cancel()
	path := "/deployments/" + url.PathEscape(pos[0]) + "/manifest"
	if f.Bool("live") {
		path = "/deployments/" + url.PathEscape(pos[0]) + "/live-manifest"
	}
	ar, ce := a.do(ctx, http.MethodGet, path, nil, nil, "", false)
	if ce != nil {
		return a.failCoded(ce)
	}
	meta := metaFrom(ar)
	if f.Bool("live") {
		data, err := decodeJSONBody(ar.Body)
		if err != nil {
			text := string(ar.Body)
			return a.emitOK(map[string]any{"manifest": text}, meta, func() { fmt.Fprint(a.stdout, text) }, "")
		}
		return a.emitOK(data, meta, nil, "")
	}
	text := string(ar.Body)
	return a.emitOK(map[string]any{"manifest": text}, meta, func() { fmt.Fprint(a.stdout, text) }, "")
}

func runDeployRollback(a *App, f *Flags, pos []string, idem func(bool) (string, error)) int {
	if ce := requirePos(pos, 1, "fast-cicd deploy rollback <deployment-id> [--target-revision N] [--apply]"); ce != nil {
		return a.failCoded(ce)
	}
	targetRev, err := f.Int("target-revision", 0)
	if err != nil {
		return a.failUsage(err.Error())
	}
	ctx, cancel := a.newCtx()
	defer cancel()
	body := map[string]any{"apply": f.Bool("apply"), "target_revision": targetRev}
	key, err := idem(true)
	if err != nil {
		return a.failUsage(err.Error())
	}
	data, meta, ce := a.doJSON(ctx, http.MethodPost, "/deployments/"+url.PathEscape(pos[0])+"/rollback", nil, body, key)
	if ce != nil {
		return a.failCoded(ce)
	}
	if !f.Bool("apply") {
		fmt.Fprintln(a.stderr, "未传 --apply，仅生成回滚预览；不会创建部署")
		return a.emitOK(data, meta, nil, stringField(mapOf(mapOf(data)["plan"]), "plan_hash"))
	}
	return a.handleDeploymentAction(ctx, data, meta, f.Bool("wait"))
}

func runDeployRetry(a *App, f *Flags, pos []string, idem func(bool) (string, error)) int {
	if ce := requirePos(pos, 1, "fast-cicd deploy retry <deployment-id> [--apply]"); ce != nil {
		return a.failCoded(ce)
	}
	ctx, cancel := a.newCtx()
	defer cancel()
	body := map[string]any{"apply": f.Bool("apply")}
	key, err := idem(true)
	if err != nil {
		return a.failUsage(err.Error())
	}
	data, meta, ce := a.doJSON(ctx, http.MethodPost, "/deployments/"+url.PathEscape(pos[0])+"/retry", nil, body, key)
	if ce != nil {
		return a.failCoded(ce)
	}
	if !f.Bool("apply") {
		fmt.Fprintln(a.stderr, "未传 --apply，仅生成重试预览；不会创建部署")
		return a.emitOK(data, meta, nil, stringField(mapOf(mapOf(data)["plan"]), "plan_hash"))
	}
	return a.handleDeploymentAction(ctx, data, meta, f.Bool("wait"))
}

// ---- approval ----

func runApprovalList(a *App, f *Flags, _ []string, _ func(bool) (string, error)) int {
	usage := "fast-cicd approval list --project <project-id> [--status STATUS]"
	pid := f.String("project")
	if ce := requireFlag(pid, "project", usage); ce != nil {
		return a.failCoded(ce)
	}
	ctx, cancel := a.newCtx()
	defer cancel()
	_, base, _, ce := a.resolveProjectPaths(ctx, pid)
	if ce != nil {
		return a.failCoded(ce)
	}
	q := url.Values{}
	if v := f.String("status"); v != "" {
		q.Set("status", v)
	}
	data, meta, ce := a.doJSON(ctx, http.MethodGet, base+"/approvals", q, nil, "")
	if ce != nil {
		return a.failCoded(ce)
	}
	return a.emitOK(data, meta, func() {
		for _, raw := range itemsOf(data) {
			ap := mapOf(raw)
			fmt.Fprintf(a.stdout, "%s\t%s\t%s\n", stringField(ap, "id"), stringField(ap, "status"), stringField(ap, "target_environment"))
		}
	}, "")
}

func runApprovalCancel(a *App, f *Flags, pos []string, idem func(bool) (string, error)) int {
	usage := "fast-cicd approval cancel <approval-id> --project <project-id>"
	if ce := requirePos(pos, 1, usage); ce != nil {
		return a.failCoded(ce)
	}
	pid := f.String("project")
	if ce := requireFlag(pid, "project", usage); ce != nil {
		return a.failCoded(ce)
	}
	ctx, cancel := a.newCtx()
	defer cancel()
	_, base, _, ce := a.resolveProjectPaths(ctx, pid)
	if ce != nil {
		return a.failCoded(ce)
	}
	key, err := idem(true)
	if err != nil {
		return a.failUsage(err.Error())
	}
	data, meta, ce := a.doJSON(ctx, http.MethodPost, base+"/approvals/"+url.PathEscape(pos[0])+"/cancel", nil, map[string]any{}, key)
	if ce != nil {
		return a.failCoded(ce)
	}
	return a.emitOK(data, meta, nil, stringField(entityOf(data, "approval"), "id"))
}

// ---- usage ----

func printRootUsage(w interface{ Write([]byte) (int, error) }) {
	fmt.Fprint(w, `fast-cicd Agent CLI

用法:
  fast-cicd auth login [--server URL] [--name NAME] [--no-wait] [--wait --device-code CODE] [--json]
  fast-cicd auth whoami [--json]
  fast-cicd project list|get|envs|images ...
  fast-cicd build list|trigger|get|wait|logs|cancel ...
  fast-cicd deploy plan|show-plan|diff|apply|promote|list|get|status|wait|diagnostics|logs|pods|pod-logs|manifest|rollback|retry ...
  fast-cicd approval list|cancel ...

全局参数:
  --server <url>            服务端地址（或 FAST_CICD_URL / 配置文件 server）
  --token <token>           Agent Token（或 FAST_CICD_TOKEN）
  --token-file <path>       Token 文件（或 FAST_CICD_TOKEN_FILE）
  --config <path>           配置文件（默认 ~/.config/fast-cicd/config.yaml）
  --timeout <duration>      整体超时，默认 600s（或 FAST_CICD_TIMEOUT）
  --request-timeout <dur>   单请求超时，默认 60s
  --json                    stdout 输出单个 JSON 文档
  --quiet                   仅输出主资源 ID
  --idempotency-key <key>   显式幂等键
`)
}

func printNounUsage(w interface{ Write([]byte) (int, error) }, noun string) {
	fmt.Fprintf(w, "用法 (%s):\n", noun)
	verbs := make([]string, 0, len(commandTree[noun]))
	for verb := range commandTree[noun] {
		verbs = append(verbs, verb)
	}
	sort.Strings(verbs)
	for _, verb := range verbs {
		fmt.Fprintf(w, "  %s %s\n", noun, verb)
	}
}

func printCommandUsage(w interface{ Write([]byte) (int, error) }, noun, verb string, spec commandSpec) {
	fmt.Fprintf(w, "用法: %s (%s %s)\n", spec.usage, noun, verb)
}
