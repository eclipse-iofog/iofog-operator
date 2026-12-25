package controllers

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	iofogclient "github.com/eclipse-iofog/iofog-go-sdk/v3/pkg/client"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
)

type fakePeerRemover struct {
	err   error
	calls [][]string
}

func (f *fakePeerRemover) RemoveNatsHubPeers(req *iofogclient.NatsHubPeersRemoveRequest) (iofogclient.NatsHubPeersRemoveResponse, error) {
	f.calls = append(f.calls, req.Servers)
	return iofogclient.NatsHubPeersRemoveResponse{}, f.err
}

func natsObjects(replicas int32, pvcs ...string) []runtime.Object {
	meta := func(name string) metav1.ObjectMeta { return metav1.ObjectMeta{Name: name, Namespace: "cp-ns"} }
	objects := []runtime.Object{&appsv1.StatefulSet{ObjectMeta: meta("nats"), Spec: appsv1.StatefulSetSpec{Replicas: ptr.To(replicas)}}}
	for _, name := range pvcs {
		objects = append(objects, &corev1.PersistentVolumeClaim{ObjectMeta: meta(name)})
	}
	return objects
}

func pvcNames(t *testing.T, r *ControlPlaneReconciler) []string {
	t.Helper()
	list := &corev1.PersistentVolumeClaimList{}
	require.NoError(t, r.Client.List(context.Background(), list))
	names := []string{}
	for i := range list.Items {
		names = append(names, list.Items[i].Name)
	}
	return names
}

func TestNextNatsReplicas(t *testing.T) {
	five := []string{"js-data-nats-0", "js-data-nats-1", "js-data-nats-2", "js-data-nats-3", "js-data-nats-4"}
	for name, tc := range map[string]struct {
		objects []runtime.Object
		desired int32
		want    int32
	}{
		"new hub":                             {nil, 3, 3},
		"unchanged":                           {natsObjects(3, five[:3]...), 3, 3},
		"scale-up in one step":                {natsObjects(2, five[:2]...), 5, 5},
		"scale-down by one":                   {natsObjects(5, five...), 2, 4},
		"hold while a removed pod has a PVC":  {natsObjects(4, five...), 2, 4},
		"scale back up during a scale-down":   {natsObjects(4, five...), 5, 5},
		"PVCs of other workloads don't count": {natsObjects(3, append(five[:3:3], "js-data-nats-x", "data-nats-7", "js-data-nats-07")...), 2, 2},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := newServiceTestReconciler(t, tc.objects...).nextNatsReplicas(context.Background(), tc.desired)
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestFinishNatsScaleDown(t *testing.T) {
	ctx := context.Background()
	all := []string{"js-data-nats-0", "js-data-nats-1", "js-data-nats-2", "js-data-nats-3"}

	t.Run("nothing removed", func(t *testing.T) {
		remover := &fakePeerRemover{}
		r := newServiceTestReconciler(t, natsObjects(4, all...)...)
		recon := r.finishNatsScaleDown(ctx, remover, 4, 4)
		require.False(t, recon.IsFinal())
		require.Empty(t, remover.calls)
	})

	t.Run("pod still running", func(t *testing.T) {
		remover := &fakePeerRemover{}
		pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "nats-3", Namespace: "cp-ns"}}
		r := newServiceTestReconciler(t, append(natsObjects(3, all...), pod)...)
		require.True(t, r.finishNatsScaleDown(ctx, remover, 3, 3).Requeue)
		require.Empty(t, remover.calls)
		require.Equal(t, all, pvcNames(t, r))
	})

	t.Run("last step", func(t *testing.T) {
		remover := &fakePeerRemover{}
		r := newServiceTestReconciler(t, natsObjects(3, all...)...)
		recon := r.finishNatsScaleDown(ctx, remover, 3, 3)
		require.False(t, recon.IsFinal())
		require.Equal(t, [][]string{{"nats-3"}}, remover.calls)
		require.Equal(t, all[:3], pvcNames(t, r))
	})

	t.Run("more steps to go", func(t *testing.T) {
		r := newServiceTestReconciler(t, natsObjects(3, all...)...)
		require.True(t, r.finishNatsScaleDown(ctx, &fakePeerRemover{}, 3, 2).Requeue)
		require.Equal(t, all[:3], pvcNames(t, r))
	})

	// Without a success from the Controller the server may still be a peer, so its data must stay.
	for name, tc := range map[string]struct {
		err   error
		retry bool
	}{
		"still online":           {iofogclient.NewHTTPError("", http.StatusConflict), true},
		"no leader":              {iofogclient.NewHTTPError("", http.StatusServiceUnavailable), true},
		"older Controller":       {iofogclient.NewNotFoundError("no such route"), true},
		"Kubernetes API failure": {iofogclient.NewHTTPError("", http.StatusInternalServerError), true},
		"timeout":                {errors.New("timeout"), true},
		"bad request":            {iofogclient.NewHTTPError("", http.StatusBadRequest), false},
		"role without the verb":  {iofogclient.NewHTTPError("", http.StatusForbidden), false},
	} {
		t.Run(name, func(t *testing.T) {
			r := newServiceTestReconciler(t, natsObjects(3, all...)...)
			recon := r.finishNatsScaleDown(ctx, &fakePeerRemover{err: tc.err}, 3, 3)
			require.Equal(t, tc.retry, recon.Requeue)
			require.Equal(t, !tc.retry, recon.Err != nil)
			require.Equal(t, all, pvcNames(t, r))
		})
	}
}

// A scale-down by several replicas goes through every step and ends at the wanted size.
func TestNatsScaleDown_StepByStep(t *testing.T) {
	ctx := context.Background()
	remover := &fakePeerRemover{}
	r := newServiceTestReconciler(t, natsObjects(5, "js-data-nats-0", "js-data-nats-1", "js-data-nats-2", "js-data-nats-3", "js-data-nats-4")...)

	const desired = 2
	for pass := 0; ; pass++ {
		require.Less(t, pass, 10)
		replicas, err := r.nextNatsReplicas(ctx, desired)
		require.NoError(t, err)
		st := &appsv1.StatefulSet{}
		require.NoError(t, r.Client.Get(ctx, types.NamespacedName{Namespace: "cp-ns", Name: "nats"}, st))
		st.Spec.Replicas = ptr.To(replicas)
		require.NoError(t, r.Client.Update(ctx, st))
		if recon := r.finishNatsScaleDown(ctx, remover, replicas, desired); !recon.IsFinal() {
			require.EqualValues(t, desired, replicas)
			break
		}
	}
	require.Equal(t, [][]string{{"nats-4"}, {"nats-3"}, {"nats-2"}}, remover.calls)
	require.Equal(t, []string{"js-data-nats-0", "js-data-nats-1"}, pvcNames(t, r))
}

func TestControllerPeerRemover_UsesSession(t *testing.T) {
	var auth, body string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if req.URL.Path == "/api/v3/nats/hub/peers/remove" {
			auth = req.Header.Get("Authorization")
			raw, _ := io.ReadAll(req.Body)
			body = string(raw)
		}
		_, _ = w.Write([]byte("{}"))
	}))
	defer srv.Close()
	baseURL, err := url.Parse(srv.URL + "/api/v3")
	require.NoError(t, err)
	session := iofogclient.New(iofogclient.Options{BaseURL: baseURL, Timeout: 5})
	session.SetAccessToken("session")

	_, err = controllerPeerRemover{session: session}.RemoveNatsHubPeers(&iofogclient.NatsHubPeersRemoveRequest{Servers: []string{"nats-3"}})
	require.NoError(t, err)
	require.Equal(t, "Bearer session", auth)
	require.JSONEq(t, `{"servers":["nats-3"]}`, body)
}
