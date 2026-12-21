// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"log/slog"
	"time"

	coordinationv1 "k8s.io/api/coordination/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

// leaseElector 用 coordination.k8s.io/v1 Lease 实现自升级 reconciler 的选主。
// 只有 leader 轮询升级 Job，避免每个控制面副本重复写状态与审计。
type leaseElector struct {
	client    kubernetes.Interface
	namespace string
	name      string
	identity  string
	log       *slog.Logger
}

const (
	leaseDurationSeconds = 15
	leaseRenewInterval   = 5 * time.Second
)

func newLeaseElector(client kubernetes.Interface, namespace, name, identity string, log *slog.Logger) *leaseElector {
	if len(name) > 63 {
		name = name[:63]
	}
	return &leaseElector{client: client, namespace: namespace, name: name, identity: identity, log: log}
}

// tryAcquire 尝试创建/续约 Lease；返回 true 表示当前副本是 leader。
func (e *leaseElector) tryAcquire(ctx context.Context) bool {
	if e == nil || e.client == nil {
		return false
	}
	now := metav1.MicroTime{Time: time.Now().UTC()}
	leases := e.client.CoordinationV1().Leases(e.namespace)
	lease, err := leases.Get(ctx, e.name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		duration := int32(leaseDurationSeconds)
		_, err = leases.Create(ctx, &coordinationv1.Lease{
			ObjectMeta: metav1.ObjectMeta{Name: e.name, Namespace: e.namespace},
			Spec: coordinationv1.LeaseSpec{
				HolderIdentity:       &e.identity,
				LeaseDurationSeconds: &duration,
				RenewTime:            &now,
			},
		}, metav1.CreateOptions{})
		if err == nil {
			return true
		}
		if apierrors.IsAlreadyExists(err) {
			return false
		}
		e.warn("create leader lease failed", err)
		return false
	}
	if err != nil {
		e.warn("read leader lease failed", err)
		return false
	}

	if holder := lease.Spec.HolderIdentity; holder != nil && *holder != "" && *holder != e.identity {
		if lease.Spec.RenewTime != nil {
			expiry := lease.Spec.RenewTime.Add(leaseDurationSeconds * time.Second)
			if expiry.After(time.Now()) {
				return false
			}
		}
	}
	duration := int32(leaseDurationSeconds)
	transitions := lease.Spec.LeaseTransitions
	if lease.Spec.HolderIdentity == nil || *lease.Spec.HolderIdentity != e.identity {
		if transitions == nil {
			transitions = new(int32)
		}
		*transitions = *transitions + 1
	}
	lease.Spec.HolderIdentity = &e.identity
	lease.Spec.LeaseDurationSeconds = &duration
	lease.Spec.RenewTime = &now
	lease.Spec.LeaseTransitions = transitions
	if _, err := leases.Update(ctx, lease, metav1.UpdateOptions{}); err != nil {
		e.warn("renew leader lease failed", err)
		return false
	}
	return true
}

func (e *leaseElector) warn(message string, err error) {
	if e.log != nil {
		e.log.Warn(message, "lease", e.name, "error", err)
	}
}
