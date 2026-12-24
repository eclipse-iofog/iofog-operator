package controllers

import (
	"context"
	"fmt"
	"time"

	op "github.com/eclipse-iofog/iofog-go-sdk/v3/pkg/k8s/operator"
	cpv3 "github.com/eclipse-iofog/iofog-operator/v3/apis/controlplanes/v3"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// conflictRequeueDelay is how often a refused ControlPlane checks whether the namespace is free.
const conflictRequeueDelay = 30 * time.Second

// namespaceHolder returns the name of the ControlPlane that the namespace belongs to. The objects of
// a control plane have fixed names, so a namespace can only hold one. The oldest ControlPlane wins,
// because the NATS data in the namespace is encrypted with its key. One that is being deleted keeps
// the namespace until it is gone.
func (r *ControlPlaneReconciler) namespaceHolder(ctx context.Context) (string, error) {
	list := &cpv3.ControlPlaneList{}
	if err := r.List(ctx, list, client.InNamespace(r.cp.Namespace)); err != nil {
		return "", err
	}

	holder := &r.cp
	for i := range list.Items {
		if createdBefore(&list.Items[i], holder) {
			holder = &list.Items[i]
		}
	}
	return holder.Name, nil
}

// createdBefore orders ControlPlanes by age. Creation times have a resolution of one second, so the
// name decides between equal ones. Neither of those has data yet. If the
// refused one was handled first, deleting it frees the objects it created.
func createdBefore(a, b *cpv3.ControlPlane) bool {
	if a.CreationTimestamp.Equal(&b.CreationTimestamp) {
		return a.Name < b.Name
	}
	return a.CreationTimestamp.Before(&b.CreationTimestamp)
}

// refuse reports the conflict in the status and changes nothing else.
func (r *ControlPlaneReconciler) refuse(ctx context.Context, holder string) op.Reconciliation {
	message := fmt.Sprintf("Namespace %s already has the ControlPlane %s. A namespace can hold only one. Delete this one, or create it in another namespace.",
		r.cp.Namespace, holder)
	if r.cp.SetConditionConflict(message) {
		r.log.Info("ControlPlane refused", "reason", message)
		if err := r.Status().Update(ctx, &r.cp); err != nil {
			return op.ReconcileWithError(err)
		}
	}
	return op.ReconcileWithRequeue(conflictRequeueDelay)
}
