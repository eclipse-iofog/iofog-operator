package controllers

import (
	"context"
	"errors"
	"testing"

	"github.com/eclipse-iofog/iofog-operator/v3/controllers/controlplanes/nats"
	util "github.com/eclipse-iofog/iofog-operator/v3/internal/util/certs"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/event"
)

func getSecret(t *testing.T, r *ControlPlaneReconciler, name string) *corev1.Secret {
	t.Helper()
	s := &corev1.Secret{}
	require.NoError(t, r.Client.Get(context.Background(), types.NamespacedName{Namespace: "cp-ns", Name: name}, s))
	return s
}

func requireCovers(t *testing.T, s *corev1.Secret, hosts ...string) {
	t.Helper()
	cert, err := util.DecodeCertificate(s.Data["tls.crt"])
	require.NoError(t, err)
	for _, h := range hosts {
		require.NoError(t, cert.VerifyHostname(h))
	}
}

var natsTLSSecretNames = []string{nats.NatsSiteCASecret, nats.NatsLocalCASecret, nats.NatsSiteServerSecret, nats.NatsMqttServerSecret}

func TestReconcileNatsTLSSecrets_CreatesAndThenLeavesUnchanged(t *testing.T) {
	r := newServiceTestReconciler(t)
	ctx := context.Background()
	require.NoError(t, r.reconcileNatsTLSSecrets(ctx, "10.0.0.5", nil))

	podAndService := []string{"nats-0.nats-headless.cp-ns.svc.cluster.local", "nats-9.nats-headless.cp-ns.svc.cluster.local", "nats.cp-ns.svc.cluster.local", "10.0.0.5"}
	requireCovers(t, getSecret(t, r, nats.NatsSiteServerSecret), podAndService...)
	requireCovers(t, getSecret(t, r, nats.NatsMqttServerSecret), append(podAndService, "localhost", "127.0.0.1")...)

	before := map[string]string{}
	for _, name := range natsTLSSecretNames {
		before[name] = getSecret(t, r, name).ResourceVersion
	}
	require.NoError(t, r.reconcileNatsTLSSecrets(ctx, "10.0.0.5", nil))
	for _, name := range natsTLSSecretNames {
		require.Equal(t, before[name], getSecret(t, r, name).ResourceVersion, name)
	}
}

func TestReconcileNatsTLSSecrets_AddressChangeReissuesInPlace(t *testing.T) {
	r := newServiceTestReconciler(t)
	ctx := context.Background()
	require.NoError(t, r.reconcileNatsTLSSecrets(ctx, "old.example.com", nil))
	ca := getSecret(t, r, nats.NatsSiteCASecret)

	// A Secret that is deleted, even for a moment, keeps hub pods from starting.
	r.Client = interceptor.NewClient(r.Client.(client.WithWatch), interceptor.Funcs{
		Delete: func(context.Context, client.WithWatch, client.Object, ...client.DeleteOption) error {
			return errors.New("unexpected delete")
		},
	})
	require.NoError(t, r.reconcileNatsTLSSecrets(ctx, "new.example.com", nil))

	for _, name := range []string{nats.NatsSiteServerSecret, nats.NatsMqttServerSecret} {
		s := getSecret(t, r, name)
		requireCovers(t, s, "new.example.com")
		cert, err := util.DecodeCertificate(s.Data["tls.crt"])
		require.NoError(t, err)
		require.Error(t, cert.VerifyHostname("old.example.com"))
	}
	require.Equal(t, ca.Data, getSecret(t, r, nats.NatsSiteCASecret).Data)
	require.Equal(t, ca.Data["tls.crt"], getSecret(t, r, nats.NatsSiteServerSecret).Data["ca.crt"])
}

// A failed update must leave the old certificate in place for the next pass.
func TestReconcileNatsTLSSecrets_FailedUpdateKeepsOldCertificate(t *testing.T) {
	r := newServiceTestReconciler(t)
	ctx := context.Background()
	require.NoError(t, r.reconcileNatsTLSSecrets(ctx, "old.example.com", nil))
	working := r.Client

	r.Client = interceptor.NewClient(working.(client.WithWatch), interceptor.Funcs{
		Update: func(context.Context, client.WithWatch, client.Object, ...client.UpdateOption) error {
			return errors.New("api server down")
		},
	})
	require.Error(t, r.reconcileNatsTLSSecrets(ctx, "new.example.com", nil))
	requireCovers(t, getSecret(t, r, nats.NatsSiteServerSecret), "old.example.com")

	r.Client = working
	require.NoError(t, r.reconcileNatsTLSSecrets(ctx, "new.example.com", nil))
	requireCovers(t, getSecret(t, r, nats.NatsSiteServerSecret), "new.example.com")
}

// testSecret returns a certificate Secret in the test namespace.
func testSecret(t *testing.T, name, subject, hosts string, ca *corev1.Secret) *corev1.Secret {
	t.Helper()
	s, err := util.GenerateSecret(name, subject, hosts, 0, ca)
	require.NoError(t, err)
	s.Namespace = "cp-ns"
	return &s
}

func TestReconcileNatsTLSSecrets_UpgradeFromPerReplicaCertificate(t *testing.T) {
	ca := testSecret(t, nats.NatsSiteCASecret, nats.NatsSiteCASecret, nats.NatsSiteCASecret, nil)
	old := testSecret(t, nats.NatsSiteServerSecret, "iofog-nats", "nats-0.nats-headless,nats-1.nats-headless", ca)
	old.Annotations = map[string]string{"datasance.com/nats-replicas": "2", "keep": "me"}

	r := newServiceTestReconciler(t, ca, old)
	require.NoError(t, r.reconcileNatsTLSSecrets(context.Background(), "", nil))

	s := getSecret(t, r, nats.NatsSiteServerSecret)
	requireCovers(t, s, "nats-1.nats-headless.cp-ns.svc.cluster.local")
	require.Equal(t, map[string]string{"keep": "me"}, s.Annotations)
}

func TestReconcileNatsTLSSecrets_KeepsCertificateFromElsewhere(t *testing.T) {
	r := newServiceTestReconciler(t)
	own := testSecret(t, nats.NatsMqttServerSecret, "own", "nats.example.com", nil)

	annotated := own.DeepCopy()
	annotated.Annotations = map[string]string{"datasance.com/nats-replicas": "2"}
	owned := own.DeepCopy()
	require.NoError(t, controllerutil.SetControllerReference(&r.cp, owned, r.Scheme))

	for name, s := range map[string]*corev1.Secret{
		"created by the user":                 own,
		"with the annotation of old versions": annotated,
		"put into the operator's Secret":      owned,
	} {
		t.Run(name, func(t *testing.T) {
			r := newServiceTestReconciler(t, s.DeepCopy())
			require.NoError(t, r.reconcileNatsTLSSecrets(context.Background(), "", nil))
			require.Equal(t, s.Data, getSecret(t, r, nats.NatsMqttServerSecret).Data)
		})
	}
}

func TestReconcileNatsTLSSecrets_AddressListSettles(t *testing.T) {
	r := newServiceTestReconciler(t)
	ctx := context.Background()
	const address = "a.example.com, 2001:DB8::1,"
	require.NoError(t, r.reconcileNatsTLSSecrets(ctx, address, nil))
	first := getSecret(t, r, nats.NatsSiteServerSecret)
	requireCovers(t, first, "a.example.com", "2001:db8::1")

	require.NoError(t, r.reconcileNatsTLSSecrets(ctx, address, nil))
	require.Equal(t, first.ResourceVersion, getSecret(t, r, nats.NatsSiteServerSecret).ResourceVersion)
}

func TestReconcileNatsTLSSecrets_ReplacedCAReissues(t *testing.T) {
	r := newServiceTestReconciler(t)
	ctx := context.Background()
	require.NoError(t, r.reconcileNatsTLSSecrets(ctx, "", nil))

	require.NoError(t, r.Client.Delete(ctx, getSecret(t, r, nats.NatsSiteCASecret)))
	require.NoError(t, r.reconcileNatsTLSSecrets(ctx, "", nil))
	require.Equal(t, getSecret(t, r, nats.NatsSiteCASecret).Data["tls.crt"], getSecret(t, r, nats.NatsSiteServerSecret).Data["ca.crt"])
}

// A CA whose key was taken out of the cluster must give an error, not end the operator process.
func TestReconcileNatsTLSSecrets_CAWithoutKey(t *testing.T) {
	r := newServiceTestReconciler(t)
	ctx := context.Background()
	require.NoError(t, r.reconcileNatsTLSSecrets(ctx, "old.example.com", nil))
	ca := getSecret(t, r, nats.NatsSiteCASecret)
	delete(ca.Data, "tls.key")
	require.NoError(t, r.Client.Update(ctx, ca))

	require.ErrorContains(t, r.reconcileNatsTLSSecrets(ctx, "new.example.com", nil), nats.NatsSiteCASecret)
	requireCovers(t, getSecret(t, r, nats.NatsSiteServerSecret), "old.example.com")
}

func TestNatsLoadBalancerAddressChanged(t *testing.T) {
	ctx := context.Background()
	svc := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: nats.ClientServiceName, Namespace: "cp-ns"}}
	svc.Status.LoadBalancer.Ingress = []corev1.LoadBalancerIngress{{IP: "10.0.0.5"}}
	r := newServiceTestReconciler(t, svc)
	r.cp.Spec.Services.Nats.Type = "LoadBalancer"

	changed, err := r.natsLoadBalancerAddressChanged(ctx)
	require.NoError(t, err)
	require.False(t, changed, "no certificate yet")

	require.NoError(t, r.reconcileNatsTLSSecrets(ctx, "10.0.0.4", nil))
	changed, err = r.natsLoadBalancerAddressChanged(ctx)
	require.NoError(t, err)
	require.True(t, changed)

	require.NoError(t, r.reconcileNatsTLSSecrets(ctx, "10.0.0.5", nil))
	changed, err = r.natsLoadBalancerAddressChanged(ctx)
	require.NoError(t, err)
	require.False(t, changed, "settled after the reissue")
}

func TestNatsLoadBalancerPredicate(t *testing.T) {
	p := natsLoadBalancerPredicate()
	before := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: nats.ClientServiceName}}
	after := before.DeepCopy()
	after.Labels = map[string]string{"a": "b"}
	require.False(t, p.Update(event.UpdateEvent{ObjectOld: before, ObjectNew: after}))

	after.Status.LoadBalancer.Ingress = []corev1.LoadBalancerIngress{{IP: "10.0.0.5"}}
	require.True(t, p.Update(event.UpdateEvent{ObjectOld: before, ObjectNew: after}))

	after.Name = "router"
	require.False(t, p.Update(event.UpdateEvent{ObjectOld: before, ObjectNew: after}))
}
