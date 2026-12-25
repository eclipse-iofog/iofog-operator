package controllers

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

const (
	oldRevision = "nats-old"
	newRevision = "nats-new"
)

func rolloutStatefulSet(replicas int32) *appsv1.StatefulSet {
	return &appsv1.StatefulSet{
		ObjectMeta: metav1.ObjectMeta{Name: "nats", Namespace: "cp-ns", UID: "sts", Generation: 2},
		Spec:       appsv1.StatefulSetSpec{Replicas: ptr.To(replicas)},
		Status:     appsv1.StatefulSetStatus{ObservedGeneration: 2, UpdateRevision: newRevision},
	}
}

// natsPod returns a hub pod that is ready, or not ready with its container in the given state.
func natsPod(ordinal int, revision string, notReady *corev1.ContainerState) *corev1.Pod {
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{
		Name:            fmt.Sprintf("nats-%d", ordinal),
		Namespace:       "cp-ns",
		UID:             types.UID(fmt.Sprintf("%s-%d", revision, ordinal)),
		Labels:          map[string]string{appsv1.ControllerRevisionHashLabelKey: revision},
		OwnerReferences: []metav1.OwnerReference{{APIVersion: "apps/v1", Kind: "StatefulSet", Name: "nats", UID: "sts", Controller: ptr.To(true)}},
	}}
	ready := corev1.ConditionTrue
	state := corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}
	if notReady != nil {
		ready, state = corev1.ConditionFalse, *notReady
	}
	pod.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodReady, Status: ready}}
	pod.Status.ContainerStatuses = []corev1.ContainerStatus{{Name: "nats", State: state}}
	return pod
}

func waiting(reason string) *corev1.ContainerState {
	return &corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: reason}}
}

func podRevisions(t *testing.T, r *ControlPlaneReconciler) map[string]string {
	t.Helper()
	list := &corev1.PodList{}
	require.NoError(t, r.Client.List(context.Background(), list))
	revisions := map[string]string{}
	for i := range list.Items {
		revisions[list.Items[i].Name] = list.Items[i].Labels[appsv1.ControllerRevisionHashLabelKey]
	}
	return revisions
}

// syncStatefulSet does one step of the StatefulSet controller: pods in order, stop at the first one
// that isn't ready, then replace the last pod of an older revision. It reports whether it did anything.
func syncStatefulSet(t *testing.T, r *ControlPlaneReconciler, st *appsv1.StatefulSet) bool {
	t.Helper()
	ctx := context.Background()
	var outdated *corev1.Pod
	for i := range int(*st.Spec.Replicas) {
		pod := &corev1.Pod{}
		err := r.Client.Get(ctx, types.NamespacedName{Namespace: "cp-ns", Name: fmt.Sprintf("nats-%d", i)}, pod)
		if k8serrors.IsNotFound(err) {
			require.NoError(t, r.Client.Create(ctx, natsPod(i, newRevision, nil)))
			return true
		}
		require.NoError(t, err)
		if !isPodReady(pod) {
			return false
		}
		if isOutdatedPod(pod, st) {
			outdated = pod
		}
	}
	if outdated == nil {
		return false
	}
	require.NoError(t, r.Client.Delete(ctx, outdated))
	return true
}

// Hub pods from before the upgrade crash because the new server.conf needs an env var that only the
// new pod template has. The StatefulSet waits for them; the operator gets the rollout moving.
func TestUnblockNatsRollout_StuckUpgrade(t *testing.T) {
	for name, crashing := range map[string][]int{"last pod": {2}, "first pod": {0}, "two pods": {0, 2}} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			st := rolloutStatefulSet(3)
			pvcs := []string{"js-data-nats-0", "js-data-nats-1", "js-data-nats-2"}
			objects := natsObjects(3, pvcs...)[1:]
			pods := map[int]*corev1.Pod{}
			for i := range 3 {
				pods[i] = natsPod(i, oldRevision, nil)
			}
			for _, i := range crashing {
				pods[i] = natsPod(i, oldRevision, waiting("CrashLoopBackOff"))
			}
			for i := range 3 {
				objects = append(objects, pods[i])
			}
			r := newServiceTestReconciler(t, objects...)
			require.False(t, syncStatefulSet(t, r, st), "the rollout must be stuck without the operator")

			for pass := 0; r.unblockNatsRollout(ctx, st).Requeue; pass++ {
				require.Less(t, pass, 10)
				for syncStatefulSet(t, r, st) {
				}
			}
			require.Equal(t, map[string]string{"nats-0": newRevision, "nats-1": newRevision, "nats-2": newRevision}, podRevisions(t, r))
			require.Equal(t, pvcs, pvcNames(t, r))
		})
	}
}

func TestUnblockNatsRollout(t *testing.T) {
	running := &corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}
	foreign := natsPod(1, oldRevision, waiting("CrashLoopBackOff"))
	foreign.OwnerReferences = nil
	terminating := natsPod(1, oldRevision, waiting("CrashLoopBackOff"))
	terminating.DeletionTimestamp = ptr.To(metav1.Now())
	terminating.Finalizers = []string{"test/hold"}
	readyAgain := natsPod(1, oldRevision, nil)
	readyAgain.Status.ContainerStatuses[0].State = *waiting("CrashLoopBackOff")

	for name, tc := range map[string]struct {
		pods    []runtime.Object
		deleted string
		requeue bool
	}{
		"healthy pods of the old revision":  {[]runtime.Object{natsPod(0, oldRevision, nil), natsPod(1, oldRevision, nil)}, "", true},
		"rollout done":                      {[]runtime.Object{natsPod(0, newRevision, nil), natsPod(1, newRevision, nil)}, "", false},
		"last old pod is being replaced":    {[]runtime.Object{natsPod(1, newRevision, nil)}, "", false},
		"ready pod is kept":                 {[]runtime.Object{natsPod(0, oldRevision, nil), readyAgain}, "", true},
		"old pod still starting":            {[]runtime.Object{natsPod(0, oldRevision, nil), natsPod(1, oldRevision, waiting("ContainerCreating"))}, "", true},
		"old pod with a first pull error":   {[]runtime.Object{natsPod(0, oldRevision, nil), natsPod(1, oldRevision, waiting("ErrImagePull"))}, "", true},
		"old pod running but not ready":     {[]runtime.Object{natsPod(0, oldRevision, nil), natsPod(1, oldRevision, running)}, "", true},
		"old pod already terminating":       {[]runtime.Object{natsPod(0, oldRevision, nil), terminating}, "", true},
		"new pod crash-looping":             {[]runtime.Object{natsPod(0, newRevision, nil), natsPod(1, newRevision, waiting("CrashLoopBackOff"))}, "", false},
		"new pod crash-looping, old behind": {[]runtime.Object{natsPod(0, newRevision, waiting("CrashLoopBackOff")), natsPod(1, oldRevision, waiting("CrashLoopBackOff"))}, "", true},
		"pod of another owner":              {[]runtime.Object{natsPod(0, oldRevision, nil), foreign}, "", true},
		"pod beyond the replica count":      {[]runtime.Object{natsPod(0, newRevision, nil), natsPod(1, newRevision, nil), natsPod(2, oldRevision, waiting("CrashLoopBackOff"))}, "", false},
		"old pod crash-looping":             {[]runtime.Object{natsPod(0, oldRevision, nil), natsPod(1, oldRevision, waiting("CrashLoopBackOff"))}, "nats-1", true},
		"old pod with a bad config":         {[]runtime.Object{natsPod(0, oldRevision, nil), natsPod(1, oldRevision, waiting("CreateContainerConfigError"))}, "nats-1", true},
		"two old pods, one per pass":        {[]runtime.Object{natsPod(0, oldRevision, waiting("CrashLoopBackOff")), natsPod(1, oldRevision, waiting("CrashLoopBackOff"))}, "nats-0", true},
	} {
		t.Run(name, func(t *testing.T) {
			r := newServiceTestReconciler(t, tc.pods...)
			want := podRevisions(t, r)
			delete(want, tc.deleted)
			recon := r.unblockNatsRollout(context.Background(), rolloutStatefulSet(2))
			require.NoError(t, recon.Err)
			require.Equal(t, tc.requeue, recon.Requeue)
			require.Equal(t, want, podRevisions(t, r))
		})
	}
}

// Until the StatefulSet controller has seen the new pod template, its status names the old revision.
func TestUnblockNatsRollout_WaitsForRevision(t *testing.T) {
	st := rolloutStatefulSet(1)
	st.Generation = 3
	r := newServiceTestReconciler(t, natsPod(0, oldRevision, waiting("CrashLoopBackOff")))
	require.True(t, r.unblockNatsRollout(context.Background(), st).Requeue)
	require.Len(t, podRevisions(t, r), 1)
}

// The delete names the exact pod that was read, so a pod that recovered or was replaced meanwhile stays.
func TestUnblockNatsRollout_PodChangedMeanwhile(t *testing.T) {
	r := newServiceTestReconciler(t, natsPod(0, oldRevision, waiting("CrashLoopBackOff")))
	var got client.DeleteOptions
	r.Client = interceptor.NewClient(r.Client.(client.WithWatch), interceptor.Funcs{
		Delete: func(_ context.Context, _ client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
			got.ApplyOptions(opts)
			return k8serrors.NewConflict(corev1.Resource("pods"), obj.GetName(), nil)
		},
	})
	recon := r.unblockNatsRollout(context.Background(), rolloutStatefulSet(1))
	require.NoError(t, recon.Err)
	require.True(t, recon.Requeue)
	require.NotNil(t, got.Preconditions)
	require.Equal(t, types.UID(oldRevision+"-0"), *got.Preconditions.UID)
	require.NotEmpty(t, *got.Preconditions.ResourceVersion)
}
