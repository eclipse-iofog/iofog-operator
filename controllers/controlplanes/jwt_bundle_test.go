package controllers

import (
	"context"
	"testing"

	"github.com/eclipse-iofog/iofog-operator/v3/controllers/controlplanes/nats"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

func (e *upgradeEnv) jwtBundle(t *testing.T) *corev1.ConfigMap {
	t.Helper()
	cm := &corev1.ConfigMap{}
	require.NoError(t, e.client.Get(context.Background(), types.NamespacedName{Namespace: "cp-ns", Name: nats.JWTBundleCMName}, cm))
	return cm
}

func TestJWTBundle_AllAccounts(t *testing.T) {
	e := newUpgradeEnvWithAnswer(t, `{"accessToken":"token","systemAccountPublicKey":"ASYS","systemAccountJwt":"sys",
		"jwtBundle":{"ASYS.jwt":"sys","AAPP.jwt":"app","AOLD.delete-claim":"claim"}}`)
	e.reconcile(t, "new")

	cm := e.jwtBundle(t)
	require.Equal(t, map[string]string{"ASYS.jwt": "sys", "AAPP.jwt": "app", "AOLD.delete-claim": "claim"}, cm.Data)
	require.True(t, metav1.IsControlledBy(cm, e.controlPlane(t)))

	// From now on the Controller updates it. Another full pass changes nothing.
	cm.Data = map[string]string{"ASYS.jwt": "sys", "ANEW.jwt": "new"}
	require.NoError(t, e.client.Update(context.Background(), cm))
	e.reconcile(t, "newer")
	require.Equal(t, cm.Data, e.jwtBundle(t).Data)
}

func TestJWTBundle_OlderController(t *testing.T) {
	e := newUpgradeEnvWithAnswer(t, `{"accessToken":"token","systemAccountPublicKey":"ASYS","systemAccountJwt":"sys"}`)
	e.reconcile(t, "new")
	require.Equal(t, map[string]string{"ASYS.jwt": "sys"}, e.jwtBundle(t).Data)
}
