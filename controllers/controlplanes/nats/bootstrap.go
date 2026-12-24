package nats

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"slices"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// jetStreamKeyField is the key of the Secret data that holds the JetStream encryption key.
const jetStreamKeyField = "jsk"

// BootstrapFromAPI is the response from GET /api/v3/nats/bootstrap (Controller).
// Controller performs bootstrap and returns this; operator only persists to K8s secrets.
// SysUserCredsBase64 is the hub system user creds file encoded in base64.
type BootstrapFromAPI struct {
	OperatorJwt            string
	OperatorPublicKey      string
	OperatorSeed           string
	SystemAccountJwt       string
	SystemAccountPublicKey string
	SysUserCredsBase64     string
	JWTBundle              map[string]string
}

// Controller-compatible secret names and data keys (see nats-auth-service.js).
const (
	OperatorSeedSecretName    = "nats-operator-seed"
	SystemAccountSeedSecret   = "nats-system-account-seed"
	HubSystemUserCredsSecret  = "nats-creds-sys-admin-hub"
	SystemAccountName         = "SYS"
	HubSystemUserName         = "admin-hub"
	HubSystemUserCredsDataKey = "admin-hub.creds"
)

// NatsBootstrapSecrets holds the secrets created by NATS bootstrap (for use in ConfigMap and mounts).
type NatsBootstrapSecrets struct {
	OperatorJWT         string
	SystemAccountJWT    string
	SystemAccountPubKey string // for JWT bundle key ${pubKey}.jwt
	CredsContent        string
	JWTBundle           map[string]string // all accounts by file name; empty from an older Controller
}

// EnsureNatsBootstrapFromController saves NATS bootstrap data from the Controller API into K8s secrets.
// The Controller handles bootstrap (GET /api/v3/nats/bootstrap); the operator only persists.
// SysUserCredsBase64 in the response is decoded from base64 before storing in the hub creds secret.
func EnsureNatsBootstrapFromController(ctx context.Context, createSecret func(context.Context, *corev1.Secret) error, namespace string, labels map[string]string, api *BootstrapFromAPI) (*NatsBootstrapSecrets, error) {
	if api == nil {
		return nil, fmt.Errorf("bootstrap API response is nil")
	}
	credsRaw, err := base64.StdEncoding.DecodeString(api.SysUserCredsBase64)
	if err != nil {
		return nil, fmt.Errorf("decode sys user creds base64: %w", err)
	}
	opSeed := []byte(api.OperatorSeed)
	opSecret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: OperatorSeedSecretName, Namespace: namespace, Labels: labels},
		Data:       map[string][]byte{"seed": opSeed},
	}
	if err := createSecret(ctx, opSecret); err != nil {
		return nil, fmt.Errorf("create operator seed secret: %w", err)
	}
	credsSecret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: HubSystemUserCredsSecret, Namespace: namespace, Labels: labels},
		Data:       map[string][]byte{HubSystemUserCredsDataKey: credsRaw},
	}
	if err := createSecret(ctx, credsSecret); err != nil {
		return nil, fmt.Errorf("create hub system user creds secret: %w", err)
	}
	return &NatsBootstrapSecrets{
		OperatorJWT:         api.OperatorJwt,
		SystemAccountJWT:    api.SystemAccountJwt,
		SystemAccountPubKey: api.SystemAccountPublicKey,
		CredsContent:        string(credsRaw),
		JWTBundle:           api.JWTBundle,
	}, nil
}

// EnsureJetStreamKeySecret returns the JetStream encryption key of the ControlPlane, from the Secret
// nats-jetstream-key-<controlplaneName>. The PVCs of the hub stay when a ControlPlane is deleted, and
// only this key can read them. So the Secret has no owner and stays too. A ControlPlane with another
// name gets the same PVCs, so it takes over the key that is there.
func EnsureJetStreamKeySecret(ctx context.Context, c client.Client, namespace, controlplaneName string, labels map[string]string) (string, error) {
	secret, err := getJetStreamKeySecret(ctx, c, namespace, controlplaneName)
	if err != nil {
		return "", err
	}
	if secret == nil {
		key, err := keptJetStreamKey(ctx, c, namespace)
		if err != nil {
			return "", err
		}
		if key == "" {
			random := make([]byte, 32)
			if _, err := rand.Read(random); err != nil {
				return "", fmt.Errorf("jetstream key rand: %w", err)
			}
			key = base64.StdEncoding.EncodeToString(random)
		}
		return key, c.Create(ctx, &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Name: JetStreamKeySecretName(controlplaneName), Namespace: namespace, Labels: labels},
			Data:       map[string][]byte{jetStreamKeyField: []byte(key)},
		})
	}

	key := string(secret.Data[jetStreamKeyField])
	if key == "" {
		return "", fmt.Errorf("the Secret %s has no %s", secret.Name, jetStreamKeyField)
	}
	if !slices.ContainsFunc(secret.OwnerReferences, isControlPlane) {
		return key, nil
	}

	// The Secret is from an earlier operator, which let several ControlPlanes into a namespace. If the
	// hub doesn't use it, the PVCs belong to the ControlPlane that left its key.
	used, err := hubUsesSecret(ctx, c, namespace, secret.Name)
	if err != nil {
		return "", err
	}
	if !used {
		kept, err := keptJetStreamKey(ctx, c, namespace)
		if err != nil {
			return "", err
		}
		if kept != "" {
			key = kept
			secret.Data[jetStreamKeyField] = []byte(kept)
		}
	}
	return key, releaseSecret(ctx, c, secret)
}

// ReleaseJetStreamKeySecret removes the ControlPlane as owner of the Secret, if there is one. A
// ControlPlane with NATS disabled can still have the PVCs of an earlier hub.
func ReleaseJetStreamKeySecret(ctx context.Context, c client.Client, namespace, controlplaneName string) error {
	secret, err := getJetStreamKeySecret(ctx, c, namespace, controlplaneName)
	if err != nil || secret == nil || !slices.ContainsFunc(secret.OwnerReferences, isControlPlane) {
		return err
	}
	return releaseSecret(ctx, c, secret)
}

// getJetStreamKeySecret returns nil if the Secret doesn't exist.
func getJetStreamKeySecret(ctx context.Context, c client.Client, namespace, controlplaneName string) (*corev1.Secret, error) {
	secret := &corev1.Secret{}
	err := c.Get(ctx, types.NamespacedName{Name: JetStreamKeySecretName(controlplaneName), Namespace: namespace}, secret)
	if k8serrors.IsNotFound(err) {
		return nil, nil
	}
	return secret, err
}

func releaseSecret(ctx context.Context, c client.Client, secret *corev1.Secret) error {
	secret.OwnerReferences = slices.DeleteFunc(secret.OwnerReferences, isControlPlane)
	return c.Update(ctx, secret)
}

// hubUsesSecret reports whether the hub StatefulSet takes its JetStream key from the Secret.
func hubUsesSecret(ctx context.Context, c client.Client, namespace, secretName string) (bool, error) {
	hub := &appsv1.StatefulSet{}
	if err := c.Get(ctx, types.NamespacedName{Name: "nats", Namespace: namespace}, hub); err != nil {
		return false, client.IgnoreNotFound(err)
	}
	for i := range hub.Spec.Template.Spec.Containers {
		for _, v := range hub.Spec.Template.Spec.Containers[i].Env {
			if v.ValueFrom != nil && v.ValueFrom.SecretKeyRef != nil && v.ValueFrom.SecretKeyRef.Name == secretName {
				return true, nil
			}
		}
	}
	return false, nil
}

func isControlPlane(owner metav1.OwnerReference) bool {
	return owner.Kind == "ControlPlane"
}

// keptJetStreamKey returns the key that a deleted ControlPlane of another name left in the namespace,
// or an empty string. A Secret that a ControlPlane owns goes away with it, so it doesn't count.
func keptJetStreamKey(ctx context.Context, c client.Client, namespace string) (string, error) {
	secrets := &corev1.SecretList{}
	if err := c.List(ctx, secrets, client.InNamespace(namespace)); err != nil {
		return "", err
	}
	kept, from := "", ""
	for i := range secrets.Items {
		s := &secrets.Items[i]
		key := string(s.Data[jetStreamKeyField])
		if !strings.HasPrefix(s.Name, JetStreamKeySecretName("")) || slices.ContainsFunc(s.OwnerReferences, isControlPlane) || key == "" {
			continue
		}
		if kept != "" && key != kept {
			return "", fmt.Errorf("the Secrets %s and %s hold different JetStream keys: delete the one that doesn't belong to the NATS PVCs", from, s.Name)
		}
		kept, from = key, s.Name
	}
	return kept, nil
}
