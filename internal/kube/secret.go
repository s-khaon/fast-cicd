// SPDX-License-Identifier: Apache-2.0

package kube

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
)

// EnsureImagePullSecret 在目标 namespace 创建或更新 Harbor robot 账号的 imagePullSecret。
func EnsureImagePullSecret(ctx context.Context, p AuthPayload, namespace, secretName, registry, username, password string) error {
	if errs := validation.IsDNS1123Label(namespace); len(errs) > 0 {
		return NewError("INVALID_NAMESPACE", "namespace 不合法", errs...)
	}
	if errs := validation.IsDNS1123Subdomain(secretName); len(errs) > 0 {
		return NewError("INVALID_SECRET_NAME", "Secret 名称不合法", errs...)
	}
	registry = normalizeRegistry(registry)
	if registry == "" || username == "" {
		return NewError("INVALID_REGISTRY", "registry 或 username 为空")
	}

	auth := base64.StdEncoding.EncodeToString([]byte(username + ":" + password))
	dockerConfig, err := json.Marshal(map[string]any{
		"auths": map[string]any{
			registry: map[string]string{
				"username": username,
				"password": password,
				"auth":     auth,
			},
		},
	})
	if err != nil {
		return err
	}

	cs, err := p.NewClientset()
	if err != nil {
		return err
	}
	secrets := cs.CoreV1().Secrets(namespace)
	desired := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      secretName,
			Namespace: namespace,
			Labels: map[string]string{
				"app.kubernetes.io/managed-by": "fast-cicd",
				"app.kubernetes.io/part-of":    "fast-cicd",
			},
		},
		Type: corev1.SecretTypeDockerConfigJson,
		Data: map[string][]byte{corev1.DockerConfigJsonKey: dockerConfig},
	}

	for attempt := 0; attempt < 3; attempt++ {
		current, err := secrets.Get(ctx, secretName, metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			if _, err := secrets.Create(ctx, desired, metav1.CreateOptions{}); err != nil {
				if apierrors.IsAlreadyExists(err) {
					continue
				}
				return fmt.Errorf("创建 imagePullSecret: %w", err)
			}
			return nil
		}
		if err != nil {
			return fmt.Errorf("读取 imagePullSecret: %w", err)
		}
		desired.ResourceVersion = current.ResourceVersion
		if _, err := secrets.Update(ctx, desired, metav1.UpdateOptions{}); err != nil {
			if apierrors.IsConflict(err) {
				continue
			}
			return fmt.Errorf("更新 imagePullSecret: %w", err)
		}
		return nil
	}
	return fmt.Errorf("更新 imagePullSecret 冲突次数过多")
}

func normalizeRegistry(registry string) string {
	for _, prefix := range []string{"https://", "http://"} {
		if len(registry) >= len(prefix) && registry[:len(prefix)] == prefix {
			registry = registry[len(prefix):]
		}
	}
	for len(registry) > 0 && registry[len(registry)-1] == '/' {
		registry = registry[:len(registry)-1]
	}
	return registry
}
