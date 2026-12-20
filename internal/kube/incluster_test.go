// SPDX-License-Identifier: Apache-2.0

package kube

import (
	"errors"
	"os"
	"testing"
)

func TestInClusterClientsetRejectsOutsidePod(t *testing.T) {
	if os.Getenv("KUBERNETES_SERVICE_HOST") != "" {
		t.Skip("running inside a Kubernetes Pod")
	}
	_, err := InClusterClientset(SelfUpgraderUserAgent)
	if err == nil {
		t.Fatal("Pod 外应拒绝")
	}
	var kubeErr *Error
	if !errors.As(err, &kubeErr) || kubeErr.Code != "NOT_IN_CLUSTER" {
		t.Fatalf("err = %#v, want NOT_IN_CLUSTER", err)
	}
}
