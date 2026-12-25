package controllers

import (
	"context"
	"slices"
	"testing"

	"github.com/eclipse-iofog/iofog-operator/v3/controllers/controlplanes/nats"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
)

func testNatsMicroservice() *microservice {
	return newNatsMicroservice(natsMicroserviceConfig{
		namespace:          "cp-ns",
		replicas:           3,
		storageSize:        nats.DefaultStorageSizePVC,
		jetStreamKeySecret: nats.JetStreamKeySecretName("test-cp"),
		serviceType:        "LoadBalancer",
	})
}

func envValue(env []corev1.EnvVar, name string) (string, bool) {
	for _, e := range env {
		if e.Name == name {
			return e.Value, true
		}
	}
	return "", false
}

func TestNewNatsMicroservice_AdvertisesPodName(t *testing.T) {
	env := testNatsMicroservice().containers[0].env

	v, _ := envValue(env, nats.ClusterAdvertiseEnv)
	require.Equal(t, "$(SELFNAME).nats-headless.cp-ns.svc.cluster.local:6222", v)
	index := func(name string) int {
		return slices.IndexFunc(env, func(e corev1.EnvVar) bool { return e.Name == name })
	}
	require.Less(t, index("SELFNAME"), index(nats.ClusterAdvertiseEnv), "Kubernetes only expands variables defined earlier")
}

func TestNewNatsMicroservice_SetsResolverAllowDeleteEnv(t *testing.T) {
	ms := testNatsMicroservice()

	v, ok := envValue(ms.containers[0].env, nats.ResolverAllowDeleteEnv)
	require.True(t, ok)
	require.Equal(t, "true", v)
}

// A hub StatefulSet from an operator without the env var gets it in its pod template, so
// the StatefulSet controller rolls the pods one at a time instead of every pod's wrapper
// restarting nats-server when the shared ConfigMap changes.
func TestCreateStatefulSet_AddsResolverAllowDeleteEnvToExistingNats(t *testing.T) {
	ms := testNatsMicroservice()
	previous := newStatefulSet("cp-ns", "test-cp", ms)
	c := &previous.Spec.Template.Spec.Containers[0]
	kept := c.Env[:0]
	for _, e := range c.Env {
		if e.Name != nats.ResolverAllowDeleteEnv {
			kept = append(kept, e)
		}
	}
	c.Env = kept

	r := newServiceTestReconciler(t, previous)
	_, err := r.createStatefulSet(context.Background(), testNatsMicroservice())
	require.NoError(t, err)

	updated := &appsv1.StatefulSet{}
	require.NoError(t, r.Client.Get(context.Background(), types.NamespacedName{Namespace: "cp-ns", Name: "nats"}, updated))
	v, ok := envValue(updated.Spec.Template.Spec.Containers[0].Env, nats.ResolverAllowDeleteEnv)
	require.True(t, ok)
	require.Equal(t, "true", v)
	require.NotEqual(t, appsv1.OnDeleteStatefulSetStrategyType, updated.Spec.UpdateStrategy.Type)
}

func TestNewNatsMicroservice_WrapperTrustsClientPortCA(t *testing.T) {
	c := testNatsMicroservice().containers[0]

	ca, _ := envValue(c.env, "NATS_CA_PATH")
	require.Equal(t, "/etc/nats/certs/nats-mqtt-server/ca.crt", ca)
}
