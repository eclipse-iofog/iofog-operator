package controllers

import (
	"context"
	"slices"
	"strconv"
	"time"

	op "github.com/eclipse-iofog/iofog-go-sdk/v3/pkg/k8s/operator"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	natsRevisionDelay = 2 * time.Second
	natsRolloutDelay  = 10 * time.Second
)

// brokenContainerReasons are the waiting reasons of a container that keeps failing to run.
// ContainerCreating and the first ErrImagePull are left out: a slow start shows them too.
var brokenContainerReasons = []string{
	"CrashLoopBackOff",
	"CreateContainerConfigError",
	"CreateContainerError",
	"RunContainerError",
	"ImagePullBackOff",
	"InvalidImageName",
}

// unblockNatsRollout replaces a hub pod that can't run and holds up the rollout. The StatefulSet
// goes through its pods in order and waits for each one to be ready before it replaces any pod. A
// pod that needs the new pod template to start would keep it waiting forever.
//
// st is the StatefulSet as the API server returned it for the last update. Only a pod of an older
// revision that isn't ready and has a broken container is deleted, one per pass. PVCs are not
// touched. It requeues until no older pod is left: a healthy one can still restart and crash before
// its turn, and nothing looks at the hub once the ControlPlane is ready.
func (r *ControlPlaneReconciler) unblockNatsRollout(ctx context.Context, st *appsv1.StatefulSet) op.Reconciliation {
	if st.Status.ObservedGeneration < st.Generation {
		// status.updateRevision still belongs to the previous pod template.
		return op.ReconcileWithRequeue(natsRevisionDelay)
	}

	var blocking *corev1.Pod // the first pod that isn't ready, unless it is missing
	blocked, outdated := false, false
	for i := range *st.Spec.Replicas {
		pod := &corev1.Pod{}
		err := r.Client.Get(ctx, types.NamespacedName{Name: natsPodPrefix + strconv.Itoa(int(i)), Namespace: st.Namespace}, pod)
		if k8serrors.IsNotFound(err) {
			blocked = true
			continue
		}
		if err != nil {
			return op.ReconcileWithError(err)
		}
		outdated = outdated || isOutdatedPod(pod, st)
		if !blocked && !isPodReady(pod) {
			blocked, blocking = true, pod
		}
	}
	if !outdated {
		return op.Continue()
	}

	if blocking != nil && blocking.DeletionTimestamp == nil && metav1.IsControlledBy(blocking, st) &&
		isOutdatedPod(blocking, st) && hasBrokenContainer(blocking) {
		r.log.Info("Deleting NATS pod that can't run and blocks the rollout", "Pod.Name", blocking.Name)
		// The preconditions keep a pod that was replaced or has changed since it was read.
		err := r.Client.Delete(ctx, blocking, client.Preconditions{UID: &blocking.UID, ResourceVersion: &blocking.ResourceVersion})
		if err != nil && !k8serrors.IsNotFound(err) && !k8serrors.IsConflict(err) {
			return op.ReconcileWithError(err)
		}
	}
	return op.ReconcileWithRequeue(natsRolloutDelay)
}

func isOutdatedPod(pod *corev1.Pod, st *appsv1.StatefulSet) bool {
	return pod.Labels[appsv1.ControllerRevisionHashLabelKey] != st.Status.UpdateRevision
}

func isPodReady(pod *corev1.Pod) bool {
	return slices.ContainsFunc(pod.Status.Conditions, func(c corev1.PodCondition) bool {
		return c.Type == corev1.PodReady && c.Status == corev1.ConditionTrue
	})
}

func hasBrokenContainer(pod *corev1.Pod) bool {
	statuses := slices.Concat(pod.Status.InitContainerStatuses, pod.Status.ContainerStatuses)
	return slices.ContainsFunc(statuses, func(s corev1.ContainerStatus) bool {
		return s.State.Waiting != nil && slices.Contains(brokenContainerReasons, s.State.Waiting.Reason)
	})
}
