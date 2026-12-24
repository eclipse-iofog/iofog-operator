package controllers

import (
	"context"
	"testing"

	cpv3 "github.com/eclipse-iofog/iofog-operator/v3/apis/controlplanes/v3"
	"github.com/eclipse-iofog/iofog-operator/v3/controllers/controlplanes/nats"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

// deleteControlPlane deletes a ControlPlane and, as the garbage collector does, what it owns.
func (e *upgradeEnv) deleteControlPlane(t *testing.T, cp *cpv3.ControlPlane) {
	t.Helper()
	require.NoError(t, e.client.Delete(context.Background(), cp))
	for _, o := range e.objects(t) {
		if metav1.IsControlledBy(o, cp) {
			require.NoError(t, e.client.Delete(context.Background(), o))
		}
	}
}

func (e *upgradeEnv) jetStreamKeySecret(t *testing.T, controlPlane string) *corev1.Secret {
	t.Helper()
	s := &corev1.Secret{}
	name := types.NamespacedName{Namespace: "cp-ns", Name: nats.JetStreamKeySecretName(controlPlane)}
	require.NoError(t, e.client.Get(context.Background(), name, s))
	require.NotEmpty(t, s.Data["jsk"])
	return s
}

func (e *upgradeEnv) recreateFirst(t *testing.T, spec *cpv3.ControlPlaneSpec) {
	t.Helper()
	require.NoError(t, e.client.Create(context.Background(), &cpv3.ControlPlane{
		ObjectMeta: metav1.ObjectMeta{Namespace: "cp-ns", Name: "test-cp", UID: "recreated", Generation: 1},
		Spec:       *spec,
	}))
	e.reconcile(t, "new")
}

func TestJetStreamKey_RecreatedControlPlane(t *testing.T) {
	e := newUpgradeEnv(t)
	e.reconcile(t, "new")
	key := e.jetStreamKeySecret(t, "test-cp").Data["jsk"]
	spec := e.controlPlane(t).Spec

	e.deleteControlPlane(t, e.controlPlane(t))
	e.recreateFirst(t, &spec)
	require.Equal(t, key, e.jetStreamKeySecret(t, "test-cp").Data["jsk"])
}

// Earlier operators made the ControlPlane the owner of the Secret. The full pass after the operator
// upgrade removes it, and leaves owners of another kind and the pods alone.
func TestJetStreamKey_UpgradeRemovesOwner(t *testing.T) {
	e := newUpgradeEnv(t)
	e.reconcile(t, "")
	s := e.jetStreamKeySecret(t, "test-cp")
	key := s.Data["jsk"]
	other := metav1.OwnerReference{APIVersion: "v1", Kind: "ConfigMap", Name: "other", UID: "other"}
	s.OwnerReferences = []metav1.OwnerReference{
		*metav1.NewControllerRef(e.controlPlane(t), cpv3.GroupVersion.WithKind("ControlPlane")), other,
	}
	require.NoError(t, e.client.Update(context.Background(), s))
	templates := e.podTemplates(t)

	e.reconcile(t, "new")
	s = e.jetStreamKeySecret(t, "test-cp")
	require.Equal(t, key, s.Data["jsk"])
	require.Equal(t, []metav1.OwnerReference{other}, s.OwnerReferences)
	require.Equal(t, templates, e.podTemplates(t))
}

func TestJetStreamKey_OtherNameTakesOver(t *testing.T) {
	e := newUpgradeEnv(t)
	e.reconcile(t, "new")
	key := e.jetStreamKeySecret(t, "test-cp").Data["jsk"]
	e.addSecond(t)
	spec := e.controlPlane(t).Spec
	e.deleteControlPlane(t, e.controlPlane(t))

	second := e.reconcileSecondUntilDone(t)
	require.True(t, second.IsReady())
	require.Equal(t, key, e.jetStreamKeySecret(t, secondRequest.Name).Data["jsk"])

	// Back to the first name: both Secrets hold the same key.
	e.deleteControlPlane(t, second)
	e.recreateFirst(t, &spec)
	require.Equal(t, key, e.jetStreamKeySecret(t, "test-cp").Data["jsk"])
}

// An earlier operator gave a second ControlPlane its own key. The hub was repaired with the first key,
// so this is the one that the PVCs need.
func TestJetStreamKey_SecondOfEarlierOperator(t *testing.T) {
	e := newUpgradeEnv(t)
	e.reconcile(t, "new")
	key := e.jetStreamKeySecret(t, "test-cp").Data["jsk"]
	e.addSecond(t)
	require.NoError(t, e.client.Create(context.Background(), &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: "cp-ns", Name: nats.JetStreamKeySecretName(secondRequest.Name), OwnerReferences: []metav1.OwnerReference{
			{APIVersion: cpv3.GroupVersion.String(), Kind: "ControlPlane", Name: secondRequest.Name, UID: "second"},
		}},
		Data: map[string][]byte{"jsk": []byte("unused")},
	}))
	e.deleteControlPlane(t, e.controlPlane(t))

	require.True(t, e.reconcileSecondUntilDone(t).IsReady())
	s := e.jetStreamKeySecret(t, secondRequest.Name)
	require.Equal(t, key, s.Data["jsk"])
	require.Empty(t, s.OwnerReferences)
}

// The key that the hub uses stays, also when an old Secret of another name is there.
func TestJetStreamKey_UpgradeKeepsKeyInUse(t *testing.T) {
	e := newUpgradeEnv(t)
	e.reconcile(t, "")
	s := e.jetStreamKeySecret(t, "test-cp")
	key := s.Data["jsk"]
	s.OwnerReferences = []metav1.OwnerReference{{Kind: "ControlPlane", Name: "test-cp", UID: "cp"}}
	require.NoError(t, e.client.Update(context.Background(), s))
	require.NoError(t, e.client.Create(context.Background(), &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: "cp-ns", Name: nats.JetStreamKeySecretName("old")},
		Data:       map[string][]byte{"jsk": []byte("old")},
	}))

	e.reconcile(t, "new")
	s = e.jetStreamKeySecret(t, "test-cp")
	require.Equal(t, key, s.Data["jsk"])
	require.Empty(t, s.OwnerReferences)
}

func TestJetStreamKey_UpgradeWithNatsDisabled(t *testing.T) {
	e := newUpgradeEnv(t)
	e.reconcile(t, "")
	s := e.jetStreamKeySecret(t, "test-cp")
	s.OwnerReferences = []metav1.OwnerReference{{Kind: "ControlPlane", Name: "test-cp", UID: "cp"}}
	require.NoError(t, e.client.Update(context.Background(), s))
	cp := e.controlPlane(t)
	disabled := false
	cp.Spec.Nats = &cpv3.Nats{Enabled: &disabled}
	require.NoError(t, e.client.Update(context.Background(), cp))

	e.reconcile(t, "new")
	require.Empty(t, e.jetStreamKeySecret(t, "test-cp").OwnerReferences)
}

func TestEnsureJetStreamKeySecret_OtherSecrets(t *testing.T) {
	e := newUpgradeEnv(t)
	ctx := context.Background()
	add := func(name, key string, owners ...metav1.OwnerReference) {
		require.NoError(t, e.client.Create(ctx, &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Namespace: "cp-ns", Name: nats.JetStreamKeySecretName(name), OwnerReferences: owners},
			Data:       map[string][]byte{"jsk": []byte(key)},
		}))
	}

	// The Secret of a ControlPlane that an earlier operator let into the namespace is not kept.
	add("owned", "owned-key", metav1.OwnerReference{Kind: "ControlPlane", Name: "owned", UID: "owned"})
	first, err := nats.EnsureJetStreamKeySecret(ctx, e.client, "cp-ns", "first", nil)
	require.NoError(t, err)
	require.NotEqual(t, "owned-key", first)

	// With two different keys the operator can't tell which one fits the PVCs.
	add("other", "other-key")
	_, err = nats.EnsureJetStreamKeySecret(ctx, e.client, "cp-ns", "second", nil)
	require.ErrorContains(t, err, "nats-jetstream-key-first and nats-jetstream-key-other hold different JetStream keys")
	require.NotContains(t, err.Error(), "other-key")

	// A ControlPlane with its own Secret is not affected.
	again, err := nats.EnsureJetStreamKeySecret(ctx, e.client, "cp-ns", "first", nil)
	require.NoError(t, err)
	require.Equal(t, first, again)
}
