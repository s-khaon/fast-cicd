// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

func TestLeaseElectorOnlyOneLeader(t *testing.T) {
	client := fake.NewSimpleClientset()
	ctx := context.Background()
	first := newLeaseElector(client, "fast-cicd", "fast-cicd-self-upgrade", "pod-a", nil)
	second := newLeaseElector(client, "fast-cicd", "fast-cicd-self-upgrade", "pod-b", nil)

	if !first.tryAcquire(ctx) {
		t.Fatal("first replica should acquire the lease")
	}
	if second.tryAcquire(ctx) {
		t.Fatal("second replica must not become leader while lease is valid")
	}
	if !first.tryAcquire(ctx) {
		t.Fatal("leader should renew its own lease")
	}

	// 模拟 leader 失联：把续约时间改成已过期，另一个副本可以接管。
	lease, err := client.CoordinationV1().Leases("fast-cicd").Get(ctx, "fast-cicd-self-upgrade", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	expired := metav1.NewMicroTime(time.Now().Add(-time.Minute))
	lease.Spec.RenewTime = &expired
	if _, err := client.CoordinationV1().Leases("fast-cicd").Update(ctx, lease, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	if !second.tryAcquire(ctx) {
		t.Fatal("second replica should take over an expired lease")
	}
	if first.tryAcquire(ctx) {
		t.Fatal("old leader must not reclaim a lease renewed by the new leader")
	}
}
