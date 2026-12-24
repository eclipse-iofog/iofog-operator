package nats

import (
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const serverConfKey = "server.conf"

// ServerConfKey returns the ConfigMap data key for server.conf (used when reading existing config for route merge).
func ServerConfKey() string {
	return serverConfKey
}

// NewNatsConfigMap creates the iofog-nats-config ConfigMap with server.conf content.
func NewNatsConfigMap(namespace, instanceName string, labels map[string]string, serverConfContent string) *corev1.ConfigMap {
	return &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Name:      ConfigMapName,
			Namespace: namespace,
			Labels:    labels,
		},
		Data: map[string]string{
			serverConfKey: serverConfContent,
		},
	}
}

// NewJWTBundleConfigMap creates the iofog-nats-jwt-bundle ConfigMap. Its keys are the file names for
// the resolver of the hub, for example ${accountPublicKey}.jwt.
//
// The hub needs all accounts at its first start: it restores a stream only if it knows the account.
// The PVCs can have streams of a deleted ControlPlane. An older Controller sends no bundle, and the
// hub then starts with the system account only.
func NewJWTBundleConfigMap(namespace string, labels map[string]string, bootstrap *NatsBootstrapSecrets) *corev1.ConfigMap {
	data := bootstrap.JWTBundle
	if len(data) == 0 {
		data = map[string]string{bootstrap.SystemAccountPubKey + ".jwt": bootstrap.SystemAccountJWT}
	}
	return &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Name:      JWTBundleCMName,
			Namespace: namespace,
			Labels:    labels,
		},
		Data: data,
	}
}
