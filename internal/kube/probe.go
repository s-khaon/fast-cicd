// SPDX-License-Identifier: Apache-2.0

package kube

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	authenticationv1 "k8s.io/api/authentication/v1"
	authorizationv1 "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/client-go/kubernetes"
)

// Check 是单个资源维度的自检结果。
type Check struct {
	Group       string   `json:"group"`
	Resource    string   `json:"resource"`
	Verbs       []string `json:"verbs"`
	DeniedVerbs []string `json:"denied_verbs,omitempty"`
	Allowed     bool     `json:"allowed"`
}

// Result 是权限自检结果。
type Result struct {
	Namespace            string          `json:"namespace"`
	NamespaceExists      bool            `json:"namespace_exists"`
	Identity             string          `json:"identity,omitempty"`
	Namespaces           []string        `json:"namespaces"`
	NamespaceListLimited bool            `json:"namespace_list_limited"`
	Quota                json.RawMessage `json:"quota,omitempty"`
	Checks               []Check         `json:"checks"`
	Warnings             []string        `json:"warnings,omitempty"`
}

var requiredVerbs = []string{"get", "list", "watch", "create", "update", "patch", "delete"}

type requiredResource struct {
	Group    string
	Resource string
	// Verbs 为空时使用 requiredVerbs；PVC 只需只读 get，平台不创建也不删除 PVC。
	Verbs []string
}

var requiredResources = []requiredResource{
	{Group: "apps", Resource: "deployments"},
	{Group: "", Resource: "services"},
	{Group: "networking.k8s.io", Resource: "ingresses"},
	{Group: "", Resource: "configmaps"},
	{Group: "", Resource: "secrets"},
	// WaitRollout 需要读 Pod 状态：缺失会在 apply 之后才失败，这里提前拦下。
	{Group: "", Resource: "pods", Verbs: []string{"get", "list"}},
	{Group: "", Resource: "persistentvolumeclaims", Verbs: []string{"get"}},
}

type forbiddenRule struct {
	Group    string
	Resource string
	Verbs    []string
	Reason   string
}

var forbiddenRules = []forbiddenRule{
	{Group: "", Resource: "*", Verbs: []string{"*"}, Reason: "具备 */* 通配权限，等同于 cluster-admin"},
	{Group: "", Resource: "nodes", Verbs: []string{"get", "list", "watch", "patch", "update"}, Reason: "具备节点级权限，超出 namespace 最小权限"},
	{Group: "", Resource: "namespaces", Verbs: []string{"create", "update", "patch", "delete"}, Reason: "具备 namespace 写权限，超出 namespace 最小权限"},
	{Group: "rbac.authorization.k8s.io", Resource: "clusterroles", Verbs: []string{"create", "update", "patch", "delete"}, Reason: "具备 ClusterRole 写权限，可自行提权"},
	{Group: "rbac.authorization.k8s.io", Resource: "clusterrolebindings", Verbs: []string{"create", "update", "patch", "delete"}, Reason: "具备 ClusterRoleBinding 写权限，可自行提权"},
}

// Probe 校验凭证是否满足 namespace 级最小权限要求。
// 具备 cluster-admin / 节点级 / namespace 写权限的凭证会被拒绝。
func Probe(ctx context.Context, p AuthPayload, namespace string) (*Result, error) {
	if errs := validation.IsDNS1123Label(namespace); len(errs) > 0 {
		return nil, NewError("INVALID_NAMESPACE", "namespace 不合法", errs...)
	}
	cs, err := p.NewClientset()
	if err != nil {
		return nil, err
	}

	for _, rule := range forbiddenRules {
		for _, verb := range rule.Verbs {
			// 禁止项均为 cluster 级资源/通配权限，必须以空 namespace 校验。
			allowed, err := review(ctx, cs, "", rule.Group, rule.Resource, verb)
			if err != nil {
				return nil, err
			}
			if allowed {
				return nil, NewError("CLUSTER_ADMIN_REJECTED",
					"拒绝高权限凭证："+rule.Reason,
					"请创建仅绑定目标 namespace Role 的 ServiceAccount，并上传其 token")
			}
		}
	}

	result := &Result{Namespace: namespace, Checks: make([]Check, 0, len(requiredResources))}
	for _, rr := range requiredResources {
		verbs := rr.Verbs
		if len(verbs) == 0 {
			verbs = requiredVerbs
		}
		check := Check{Group: rr.Group, Resource: rr.Resource, Verbs: verbs}
		for _, verb := range verbs {
			allowed, err := review(ctx, cs, namespace, rr.Group, rr.Resource, verb)
			if err != nil {
				return nil, err
			}
			if !allowed {
				check.DeniedVerbs = append(check.DeniedVerbs, verb)
			}
		}
		check.Allowed = len(check.DeniedVerbs) == 0
		result.Checks = append(result.Checks, check)
	}

	denied := make([]string, 0)
	pvcDenied := false
	for _, c := range result.Checks {
		if !c.Allowed {
			denied = append(denied, fmt.Sprintf("%s/%s 缺少 %s", c.Group, c.Resource, strings.Join(c.DeniedVerbs, ",")))
			if c.Resource == "persistentvolumeclaims" {
				pvcDenied = true
			}
		}
	}
	if pvcDenied {
		// 明确提示补 Role，而不是静默跳过存储能力。
		denied = append(denied, "请在 target SA 的 Role 增加 persistentvolumeclaims 的 get（只读），否则无法校验引用的 PVC")
	}
	if len(denied) > 0 {
		return nil, NewError("RBAC_DENIED",
			"凭证在 namespace "+namespace+" 内权限不足",
			denied...)
	}

	// namespace 存在性通过 list deployments 判定：403 与 404 语义不同。
	if _, err := cs.AppsV1().Deployments(namespace).List(ctx, metav1.ListOptions{Limit: 1}); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, NewError("NAMESPACE_NOT_FOUND", "namespace "+namespace+" 不存在或不可见")
		}
		if apierrors.IsForbidden(err) {
			return nil, NewError("RBAC_DENIED", "凭证无权访问 namespace "+namespace)
		}
		return nil, NewError("API_UNREACHABLE", "访问 Kubernetes API 失败", sanitize(err))
	}
	result.NamespaceExists = true

	if identity, warn := selfIdentity(ctx, cs); warn != "" {
		result.Warnings = append(result.Warnings, warn)
	} else {
		result.Identity = identity
	}

	namespaces, limited, warn := visibleNamespaces(ctx, cs, namespace)
	result.Namespaces = namespaces
	result.NamespaceListLimited = limited
	if warn != "" {
		result.Warnings = append(result.Warnings, warn)
	}

	if quota, warn := quotaSnapshot(ctx, cs, namespace); warn != "" {
		result.Warnings = append(result.Warnings, warn)
	} else {
		result.Quota = quota
	}

	return result, nil
}

// ListVisibleNamespaces 返回凭证可见的 namespace；namespace 级 SA 通常只能看到目标 namespace。
func ListVisibleNamespaces(ctx context.Context, p AuthPayload, targetNamespace string) ([]string, bool, string, error) {
	cs, err := p.NewClientset()
	if err != nil {
		return nil, false, "", err
	}
	namespaces, limited, warn := visibleNamespaces(ctx, cs, targetNamespace)
	return namespaces, limited, warn, nil
}

func review(ctx context.Context, cs kubernetes.Interface, namespace, group, resource, verb string) (bool, error) {
	ssar := &authorizationv1.SelfSubjectAccessReview{
		Spec: authorizationv1.SelfSubjectAccessReviewSpec{
			ResourceAttributes: &authorizationv1.ResourceAttributes{
				Namespace: namespace,
				Verb:      verb,
				Group:     group,
				Resource:  resource,
			},
		},
	}
	resp, err := cs.AuthorizationV1().SelfSubjectAccessReviews().Create(ctx, ssar, metav1.CreateOptions{})
	if err != nil {
		if apierrors.IsForbidden(err) || apierrors.IsUnauthorized(err) {
			return false, NewError("RBAC_DENIED", "无法执行 SelfSubjectAccessReview，凭证可能已失效")
		}
		return false, NewError("API_UNREACHABLE", "访问 Kubernetes API 失败", sanitize(err))
	}
	return resp.Status.Allowed, nil
}

func selfIdentity(ctx context.Context, cs kubernetes.Interface) (string, string) {
	resp, err := cs.AuthenticationV1().SelfSubjectReviews().Create(ctx, &authenticationv1.SelfSubjectReview{}, metav1.CreateOptions{})
	if err != nil {
		return "", "无法读取凭证身份（缺少 selfsubjectreviews 权限），不影响权限结论"
	}
	return resp.Status.UserInfo.Username, ""
}

func visibleNamespaces(ctx context.Context, cs kubernetes.Interface, targetNamespace string) ([]string, bool, string) {
	list, err := cs.CoreV1().Namespaces().List(ctx, metav1.ListOptions{Limit: 100})
	if err != nil {
		if apierrors.IsForbidden(err) {
			return []string{targetNamespace}, true, "凭证无 cluster 级 namespace 列表权限，仅显示目标 namespace"
		}
		return []string{targetNamespace}, true, "读取 namespace 列表失败，仅显示目标 namespace"
	}
	names := make([]string, 0, len(list.Items))
	for _, item := range list.Items {
		names = append(names, item.Name)
	}
	return names, false, ""
}

type quotaItem struct {
	Name string            `json:"name"`
	Hard map[string]string `json:"hard"`
	Used map[string]string `json:"used"`
}

type limitRangeItem struct {
	Name   string                `json:"name"`
	Limits []limitRangeLimitItem `json:"limits"`
}

type limitRangeLimitItem struct {
	Type                 string            `json:"type"`
	Default              map[string]string `json:"default,omitempty"`
	DefaultRequest       map[string]string `json:"default_request,omitempty"`
	Max                  map[string]string `json:"max,omitempty"`
	Min                  map[string]string `json:"min,omitempty"`
	MaxLimitRequestRatio map[string]string `json:"max_limit_request_ratio,omitempty"`
}

func resourceMap(list corev1.ResourceList) map[string]string {
	if len(list) == 0 {
		return nil
	}
	out := make(map[string]string, len(list))
	for k, v := range list {
		out[string(k)] = v.String()
	}
	return out
}

func quotaSnapshot(ctx context.Context, cs kubernetes.Interface, namespace string) (json.RawMessage, string) {
	list, err := cs.CoreV1().ResourceQuotas(namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		if apierrors.IsForbidden(err) {
			return nil, "无法读取 ResourceQuota（缺少 resourcequotas 权限），部署预检将跳过配额校验"
		}
		return nil, "读取 ResourceQuota 失败，部署预检将跳过配额校验"
	}
	items := make([]quotaItem, 0, len(list.Items))
	for _, q := range list.Items {
		item := quotaItem{Name: q.Name, Hard: map[string]string{}, Used: map[string]string{}}
		for k, v := range q.Status.Hard {
			item.Hard[string(k)] = v.String()
		}
		for k, v := range q.Status.Used {
			item.Used[string(k)] = v.String()
		}
		items = append(items, item)
	}
	payload := map[string]any{"items": items}
	// LimitRange 读取是可选增强：缺少权限不影响自检通过，只不在页面展示默认限制。
	if ranges, lrErr := cs.CoreV1().LimitRanges(namespace).List(ctx, metav1.ListOptions{}); lrErr == nil {
		lrItems := make([]limitRangeItem, 0, len(ranges.Items))
		for _, lr := range ranges.Items {
			item := limitRangeItem{Name: lr.Name, Limits: make([]limitRangeLimitItem, 0, len(lr.Spec.Limits))}
			for _, limit := range lr.Spec.Limits {
				item.Limits = append(item.Limits, limitRangeLimitItem{
					Type:                 string(limit.Type),
					Default:              resourceMap(limit.Default),
					DefaultRequest:       resourceMap(limit.DefaultRequest),
					Max:                  resourceMap(limit.Max),
					Min:                  resourceMap(limit.Min),
					MaxLimitRequestRatio: resourceMap(limit.MaxLimitRequestRatio),
				})
			}
			lrItems = append(lrItems, item)
		}
		payload["limit_ranges"] = lrItems
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, "序列化 ResourceQuota 失败"
	}
	return raw, ""
}

func sanitize(err error) string {
	msg := err.Error()
	if len(msg) > 300 {
		msg = msg[:300]
	}
	return msg
}
