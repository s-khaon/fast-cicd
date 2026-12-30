// SPDX-License-Identifier: Apache-2.0

package deploy

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/intstr"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/fast-cicd/fast-cicd/internal/kube"
)

func TestReadLiveExtractsDeploymentServiceIngressAndManagedObjects(t *testing.T) {
	ctx := context.Background()
	replicas := int32(3)
	labels := map[string]string{
		"app.kubernetes.io/name":       "web",
		"app.kubernetes.io/instance":   "web",
		"app.kubernetes.io/managed-by": "fast-cicd",
	}
	pathType := networkingv1.PathTypePrefix
	dep := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "app-a", Labels: labels},
		Spec: appsv1.DeploymentSpec{
			Replicas: &replicas,
			Strategy: appsv1.DeploymentStrategy{
				Type: appsv1.RollingUpdateDeploymentStrategyType,
				RollingUpdate: &appsv1.RollingUpdateDeployment{
					MaxSurge:       intstrPtr(intstr.FromString("25%")),
					MaxUnavailable: intstrPtr(intstr.FromInt(0)),
				},
			},
			Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
				Containers: []corev1.Container{{
					Name:  "web",
					Image: "harbor.example.com/team/web@sha256:" + strings.Repeat("b", 64),
					Ports: []corev1.ContainerPort{{Name: "http", ContainerPort: 3000, Protocol: corev1.ProtocolTCP}},
					Env: []corev1.EnvVar{
						{Name: "APP_ENV", Value: "prod"},
						{Name: "API_TOKEN", ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{
							LocalObjectReference: corev1.LocalObjectReference{Name: "web-secret"}, Key: "token",
						}}},
						{Name: "BOOTSTRAP_EMAIL", ValueFrom: &corev1.EnvVarSource{ConfigMapKeyRef: &corev1.ConfigMapKeySelector{
							LocalObjectReference: corev1.LocalObjectReference{Name: "web-config"}, Key: "bootstrap_email",
						}}},
					},
					EnvFrom: []corev1.EnvFromSource{
						{ConfigMapRef: &corev1.ConfigMapEnvSource{LocalObjectReference: corev1.LocalObjectReference{Name: "web-config"}}},
					},
					Resources: corev1.ResourceRequirements{
						Requests: corev1.ResourceList{
							corev1.ResourceCPU:    resource.MustParse("250m"),
							corev1.ResourceMemory: resource.MustParse("256Mi"),
						},
						Limits: corev1.ResourceList{
							corev1.ResourceCPU:    resource.MustParse("1"),
							corev1.ResourceMemory: resource.MustParse("1Gi"),
						},
					},
					ReadinessProbe: &corev1.Probe{
						ProbeHandler: corev1.ProbeHandler{HTTPGet: &corev1.HTTPGetAction{
							Path: "/healthz", Port: intstr.FromInt(3000),
						}},
						InitialDelaySeconds: 5, PeriodSeconds: 10, TimeoutSeconds: 2, FailureThreshold: 3,
					},
					VolumeMounts: []corev1.VolumeMount{
						{Name: "data", MountPath: "/data"},
						{Name: "cm-web-config", MountPath: "/etc/web"},
						{Name: "sec-web-secret", MountPath: "/etc/secret", ReadOnly: true},
					},
				}},
				Volumes: []corev1.Volume{
					{Name: "data", VolumeSource: corev1.VolumeSource{
						PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: "web-data"},
					}},
					{Name: "cm-web-config", VolumeSource: corev1.VolumeSource{
						ConfigMap: &corev1.ConfigMapVolumeSource{LocalObjectReference: corev1.LocalObjectReference{Name: "web-config"}},
					}},
					{Name: "sec-web-secret", VolumeSource: corev1.VolumeSource{
						Secret: &corev1.SecretVolumeSource{SecretName: "web-secret"},
					}},
				},
			}},
		},
	}
	svc := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "app-a", Labels: labels},
		Spec: corev1.ServiceSpec{Ports: []corev1.ServicePort{{
			Name: "http", Port: 80, TargetPort: intstr.FromInt(3000), Protocol: corev1.ProtocolTCP,
		}}},
	}
	ing := &networkingv1.Ingress{
		ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "app-a", Labels: labels},
		Spec: networkingv1.IngressSpec{
			Rules: []networkingv1.IngressRule{{
				Host: "web.prod.example.com",
				IngressRuleValue: networkingv1.IngressRuleValue{HTTP: &networkingv1.HTTPIngressRuleValue{
					Paths: []networkingv1.HTTPIngressPath{{Path: "/", PathType: &pathType}},
				}},
			}},
			TLS: []networkingv1.IngressTLS{{Hosts: []string{"web.prod.example.com"}, SecretName: "web-tls"}},
		},
	}
	cm := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: "web-config", Namespace: "app-a", Labels: labels},
		Data:       map[string]string{"APP_MODE": "prod"},
	}
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "web-secret", Namespace: "app-a", Labels: labels},
		Data:       map[string][]byte{"token": []byte("super-secret-token")},
	}
	// 外部（非平台托管）ConfigMap 只被引用，不应被同步为托管对象。
	externalCM := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: "external-config", Namespace: "app-a"},
		Data:       map[string]string{"EXTERNAL": "1"},
	}
	dep.Spec.Template.Spec.Containers[0].EnvFrom = append(dep.Spec.Template.Spec.Containers[0].EnvFrom,
		corev1.EnvFromSource{ConfigMapRef: &corev1.ConfigMapEnvSource{LocalObjectReference: corev1.LocalObjectReference{Name: "external-config"}}})

	cs := fake.NewSimpleClientset(dep, svc, ing, cm, secret, externalCM)
	cluster := NewKubeClusterWithClients(kube.AuthPayload{}, cs, nil)
	live, err := cluster.ReadLive(ctx, "app-a", "web")
	if err != nil {
		t.Fatal(err)
	}
	if !live.Found || live.Replicas != 3 {
		t.Fatalf("live found=%v replicas=%d", live.Found, live.Replicas)
	}
	if live.ImageRepository != "harbor.example.com/team/web" || !strings.HasPrefix(live.ImageDigest, "sha256:") {
		t.Fatalf("image = %q digest=%q", live.ImageRepository, live.ImageDigest)
	}
	if len(live.Ports) != 1 || live.Ports[0].ContainerPort != 3000 || live.Ports[0].ServicePort != 80 {
		t.Fatalf("ports = %+v", live.Ports)
	}
	if len(live.Env) != 3 || live.Env[0].Name != "APP_ENV" || live.Env[1].SecretRef == nil || live.Env[1].SecretRef.Key != "token" ||
		live.Env[2].ConfigMapRef == nil || live.Env[2].ConfigMapRef.Name != "web-config" || live.Env[2].ConfigMapRef.Key != "bootstrap_email" {
		t.Fatalf("env = %+v", live.Env)
	}
	if len(live.EnvFrom) != 2 || live.EnvFrom[0].ConfigMapRef != "web-config" || live.EnvFrom[1].ConfigMapRef != "external-config" {
		t.Fatalf("envFrom = %+v", live.EnvFrom)
	}
	if live.Resources == nil || live.Resources.Requests.CPU != "250m" || live.Resources.Limits.Memory != "1Gi" {
		t.Fatalf("resources = %+v", live.Resources)
	}
	if live.Probes == nil || live.Probes.Readiness == nil || live.Probes.Readiness.Path != "/healthz" {
		t.Fatalf("probes = %+v", live.Probes)
	}
	if live.Strategy == nil || live.Strategy.MaxSurge != "25%" || live.Strategy.MaxUnavailable != "0" {
		t.Fatalf("strategy = %+v", live.Strategy)
	}
	if live.Ingress == nil || !live.Ingress.Enabled || live.Ingress.Host != "web.prod.example.com" || live.Ingress.TLSSecret != "web-tls" {
		t.Fatalf("ingress = %+v", live.Ingress)
	}
	if len(live.Volumes) != 1 || live.Volumes[0].PersistentVolumeClaim == nil || live.Volumes[0].PersistentVolumeClaim.ClaimName != "web-data" || len(live.VolumeMounts) != 1 {
		t.Fatalf("volumes = %+v mounts=%+v", live.Volumes, live.VolumeMounts)
	}
	if len(live.ConfigMaps) != 1 || live.ConfigMaps[0].Name != "web-config" || live.ConfigMaps[0].MountPath != "/etc/web" || live.ConfigMaps[0].Data["APP_MODE"] != "prod" {
		t.Fatalf("configMaps = %+v", live.ConfigMaps)
	}
	if len(live.Secrets) != 1 || live.Secrets[0].Name != "web-secret" || live.Secrets[0].StringData["token"] != "super-secret-token" {
		t.Fatalf("secrets = %+v", live.Secrets)
	}
}

func TestReadLiveHostPathVolume(t *testing.T) {
	ctx := context.Background()
	labels := map[string]string{"app.kubernetes.io/name": "web", "app.kubernetes.io/instance": "web"}
	replicas := int32(1)
	dep := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "app-a", Labels: labels},
		Spec: appsv1.DeploymentSpec{
			Replicas: &replicas,
			Selector: &metav1.LabelSelector{MatchLabels: labels},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: labels},
				Spec: corev1.PodSpec{
					Volumes: []corev1.Volume{{
						Name: "data",
						VolumeSource: corev1.VolumeSource{HostPath: &corev1.HostPathVolumeSource{
							Path: "/data/esp-control-web", Type: hostPathTypePtr(corev1.HostPathDirectoryOrCreate),
						}},
					}},
					Containers: []corev1.Container{{
						Name:  "web",
						Image: "ccr.ccs.tencentyun.com/skhaon/esp-control-web:v0.2.0",
						VolumeMounts: []corev1.VolumeMount{{
							Name: "data", MountPath: "/data",
						}},
					}},
				},
			},
		},
	}
	svc := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "app-a"}}
	cluster := NewKubeClusterWithClients(kube.AuthPayload{}, fake.NewSimpleClientset(dep, svc), nil)
	live, err := cluster.ReadLive(ctx, "app-a", "web")
	if err != nil {
		t.Fatal(err)
	}
	if len(live.Volumes) != 1 || live.Volumes[0].HostPath == nil || live.Volumes[0].HostPath.Path != "/data/esp-control-web" || live.Volumes[0].HostPath.Type != "DirectoryOrCreate" {
		t.Fatalf("volumes = %+v", live.Volumes)
	}
	if len(live.VolumeMounts) != 1 || live.VolumeMounts[0].MountPath != "/data" {
		t.Fatalf("mounts = %+v", live.VolumeMounts)
	}
}

func hostPathTypePtr(t corev1.HostPathType) *corev1.HostPathType { return &t }

func TestReadLiveNotFoundReturnsFoundFalse(t *testing.T) {
	cluster := NewKubeClusterWithClients(kube.AuthPayload{}, fake.NewSimpleClientset(), nil)
	live, err := cluster.ReadLive(context.Background(), "app-a", "missing")
	if err != nil {
		t.Fatal(err)
	}
	if live.Found {
		t.Fatalf("expected found=false: %+v", live)
	}
}

func TestInspectListsManagedConfigResourcesWithoutSecretValues(t *testing.T) {
	ctx := context.Background()
	labels := map[string]string{
		"app.kubernetes.io/name":       "web",
		"app.kubernetes.io/instance":   "web",
		"app.kubernetes.io/managed-by": "fast-cicd",
	}
	dep := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "app-a", Labels: labels},
		Spec: appsv1.DeploymentSpec{
			Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "web", Image: "registry.example.com/web:1"}}}},
		},
	}
	cm := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: "web-config", Namespace: "app-a", Labels: labels},
		Data:       map[string]string{"APP_MODE": "prod", "BETA": "1"},
	}
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "web-secret", Namespace: "app-a", Labels: labels},
		Type:       corev1.SecretTypeOpaque,
		Data:       map[string][]byte{"token": []byte("super-secret-token"), "api_key": []byte("another-secret")},
	}
	otherAppSecret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "other-secret", Namespace: "app-a", Labels: map[string]string{
			"app.kubernetes.io/instance":   "other",
			"app.kubernetes.io/managed-by": "fast-cicd",
		}},
		Data: map[string][]byte{"token": []byte("other-token")},
	}
	unmanagedCM := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: "external-config", Namespace: "app-a", Labels: map[string]string{
			"app.kubernetes.io/instance": "web",
		}},
		Data: map[string]string{"EXTERNAL": "1"},
	}
	cs := fake.NewSimpleClientset(dep, cm, secret, otherAppSecret, unmanagedCM)
	cluster := NewKubeClusterWithClients(kube.AuthPayload{}, cs, nil)
	status, err := cluster.Inspect(ctx, "app-a", "web")
	if err != nil {
		t.Fatal(err)
	}
	if len(status.ConfigMaps) != 1 || status.ConfigMaps[0].Name != "web-config" ||
		strings.Join(status.ConfigMaps[0].Keys, ",") != "APP_MODE,BETA" {
		t.Fatalf("config maps = %+v", status.ConfigMaps)
	}
	if len(status.Secrets) != 1 || status.Secrets[0].Name != "web-secret" || status.Secrets[0].Type != "Opaque" ||
		strings.Join(status.Secrets[0].Keys, ",") != "api_key,token" {
		t.Fatalf("secrets = %+v", status.Secrets)
	}
	raw, err := json.Marshal(status)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"super-secret-token", "another-secret", "other-token", "prod"} {
		if strings.Contains(string(raw), forbidden) {
			t.Fatalf("status leaked value %q: %s", forbidden, raw)
		}
	}
}

func TestLiveManifestReadsClusterObjectsAndRedactsSecret(t *testing.T) {
	ctx := context.Background()
	dep := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "apps/v1",
		"kind":       "Deployment",
		"metadata": map[string]any{
			"name":          "web",
			"namespace":     "app-a",
			"managedFields": []any{map[string]any{"manager": "fast-cicd"}},
		},
		"spec":   map[string]any{"replicas": int64(2)},
		"status": map[string]any{"readyReplicas": int64(2)},
	}}
	secret := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1",
		"kind":       "Secret",
		"metadata":   map[string]any{"name": "web-secret", "namespace": "app-a"},
		"data":       map[string]any{"token": "c3VwZXItc2VjcmV0"},
	}}
	dyn := dynamicfake.NewSimpleDynamicClient(runtime.NewScheme(), dep, secret)
	cluster := NewKubeClusterWithClients(kube.AuthPayload{}, fake.NewSimpleClientset(), dyn)
	manifest := []byte("apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: web\n  namespace: app-a\n---\napiVersion: v1\nkind: Secret\nmetadata:\n  name: web-secret\n  namespace: app-a\n---\napiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: web-config\n  namespace: app-a\n")
	out, err := cluster.LiveManifest(ctx, "app-a", manifest)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"kind: Deployment", "replicas: 2", "kind: Secret", "token: <redacted>", "ConfigMap/web-config 当前不在集群中"} {
		if !strings.Contains(out, want) {
			t.Fatalf("live manifest missing %q:\n%s", want, out)
		}
	}
	for _, forbidden := range []string{"readyReplicas", "managedFields:", "c3VwZXItc2VjcmV0", "manager: fast-cicd"} {
		if strings.Contains(out, forbidden) {
			t.Fatalf("live manifest leaked %q:\n%s", forbidden, out)
		}
	}
}

func intstrPtr(v intstr.IntOrString) *intstr.IntOrString { return &v }
