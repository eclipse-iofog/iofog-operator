package controllers

import (
	"context"
	"testing"
	"time"

	cpv3 "github.com/eclipse-iofog/iofog-operator/v3/apis/controlplanes/v3"
	"github.com/eclipse-iofog/iofog-operator/v3/controllers/controlplanes/nats"
	"github.com/go-logr/logr"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	cond "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

var secondRequest = ctrl.Request{NamespacedName: types.NamespacedName{Namespace: "cp-ns", Name: "a-second-cp"}}

// addSecond creates a younger ControlPlane with the same spec in the namespace. Its name sorts first.
func (e *upgradeEnv) addSecond(t *testing.T) {
	t.Helper()
	require.NoError(t, e.client.Create(context.Background(), &cpv3.ControlPlane{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: "cp-ns", Name: secondRequest.Name, UID: "second", Generation: 1,
			CreationTimestamp: metav1.NewTime(time.Unix(1000, 0)),
		},
		Spec: e.controlPlane(t).Spec,
	}))
}

func (e *upgradeEnv) reconcileSecond(t *testing.T) (ctrl.Result, *cpv3.ControlPlane) {
	t.Helper()
	r := &ControlPlaneReconciler{Client: e.client, Log: logr.Discard(), Scheme: e.scheme, BuildID: "new", controllerURL: e.controllerURL}
	result, err := r.Reconcile(context.Background(), secondRequest)
	require.NoError(t, err)
	cp := &cpv3.ControlPlane{}
	require.NoError(t, e.client.Get(context.Background(), secondRequest.NamespacedName, cp))
	return result, cp
}

// objects returns everything the operator created in the namespace.
func (e *upgradeEnv) objects(t *testing.T) []client.Object {
	t.Helper()
	var objects []client.Object
	for _, list := range []client.ObjectList{
		&appsv1.DeploymentList{}, &appsv1.StatefulSetList{}, &corev1.ConfigMapList{}, &corev1.SecretList{},
		&corev1.ServiceList{}, &corev1.ServiceAccountList{}, &rbacv1.RoleList{}, &rbacv1.RoleBindingList{},
	} {
		require.NoError(t, e.client.List(context.Background(), list, client.InNamespace("cp-ns")))
		require.NoError(t, cond.EachListItem(list, func(o runtime.Object) error {
			objects = append(objects, o.(client.Object))
			return nil
		}))
	}
	require.NotEmpty(t, objects)
	return objects
}

func TestSecondControlPlane_Refused(t *testing.T) {
	e := newUpgradeEnv(t)
	e.reconcile(t, "new")
	before := e.objects(t)
	e.addSecond(t)

	result, second := e.reconcileSecond(t)
	require.Equal(t, conflictRequeueDelay, result.RequeueAfter)
	require.Equal(t, "conflict", second.GetCondition())
	message := cond.FindStatusCondition(second.Status.Conditions, "conflict").Message
	require.Contains(t, message, "cp-ns")
	require.Contains(t, message, "test-cp")
	require.Equal(t, before, e.objects(t))

	// Later checks write nothing, and the first ControlPlane goes on as before.
	e.writes.Store(0)
	e.reconcileSecond(t)
	e.reconcile(t, "new")
	require.Zero(t, e.writes.Load())
	e.reconcile(t, "newer")
	e.requireCurrentHub(t)
}

func TestSecondControlPlane_StartsWhenNamespaceIsFree(t *testing.T) {
	e := newUpgradeEnv(t)
	e.reconcile(t, "new")
	e.addSecond(t)
	e.reconcileSecond(t)

	// The garbage collector removes the objects of a deleted ControlPlane.
	require.NoError(t, e.client.Delete(context.Background(), e.controlPlane(t)))
	for _, o := range e.objects(t) {
		require.NoError(t, e.client.Delete(context.Background(), o))
	}

	var second *cpv3.ControlPlane
	for range 5 {
		var result ctrl.Result
		if result, second = e.reconcileSecond(t); result.IsZero() {
			break
		}
	}
	require.True(t, second.IsReady())
	require.Empty(t, cond.FindStatusCondition(second.Status.Conditions, "conflict").Message)
}

// With an earlier operator, a second ControlPlane could already have taken over the hub. The first
// one gets it back with the upgrade.
func TestSecondControlPlane_UpgradeAfterTakeover(t *testing.T) {
	e := newUpgradeEnv(t)
	e.reconcile(t, "")
	e.addSecond(t)
	_, st := e.hub(t)
	key := st.Spec.Template.Spec.Containers[0].Env
	owner := st.OwnerReferences

	taken := st.DeepCopy()
	taken.OwnerReferences[0].Name, taken.OwnerReferences[0].UID = secondRequest.Name, "second"
	for i := range taken.Spec.Template.Spec.Containers[0].Env {
		if v := &taken.Spec.Template.Spec.Containers[0].Env[i]; v.Name == "JETSTREAM_KEY" {
			v.ValueFrom.SecretKeyRef.Name = nats.JetStreamKeySecretName(secondRequest.Name)
		}
	}
	require.NoError(t, e.client.Update(context.Background(), taken))

	e.reconcileSecond(t)
	e.reconcile(t, "new")
	_, st = e.hub(t)
	require.Equal(t, key, st.Spec.Template.Spec.Containers[0].Env)
	require.Equal(t, owner, st.OwnerReferences)

	// The second one doesn't take it again.
	before := e.objects(t)
	e.reconcileSecond(t)
	require.Equal(t, before, e.objects(t))
}

// Objects can have no owner, or the UID of a ControlPlane that was deleted and created again.
func TestSingleControlPlane_OtherOwners(t *testing.T) {
	for name, uid := range map[string]types.UID{"no owner": "", "old owner": "deleted"} {
		t.Run(name, func(t *testing.T) {
			e := newUpgradeEnv(t)
			e.reconcile(t, "")
			for _, o := range e.objects(t) {
				owners := o.GetOwnerReferences()
				if uid == "" {
					owners = nil
				}
				for i := range owners {
					owners[i].UID = uid
				}
				o.SetOwnerReferences(owners)
				require.NoError(t, e.client.Update(context.Background(), o))
			}

			e.reconcile(t, "new")
			_, st := e.hub(t)
			require.True(t, metav1.IsControlledBy(st, e.controlPlane(t)))
		})
	}
}

func TestCreatedBefore(t *testing.T) {
	at := func(name string, sec int64) *cpv3.ControlPlane {
		return &cpv3.ControlPlane{ObjectMeta: metav1.ObjectMeta{Name: name, CreationTimestamp: metav1.NewTime(time.Unix(sec, 0))}}
	}
	require.True(t, createdBefore(at("b", 1), at("a", 2)))
	require.False(t, createdBefore(at("a", 2), at("b", 1)))
	require.True(t, createdBefore(at("a", 1), at("b", 1)))
	require.False(t, createdBefore(at("b", 1), at("a", 1)))
}
