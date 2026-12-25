package nats

import (
	"context"
	"fmt"
	"maps"
	"net"
	"strings"

	corev1 "k8s.io/api/core/v1"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	util "github.com/eclipse-iofog/iofog-operator/v3/internal/util/certs"
)

// NATS TLS secret names (aligned with Controller nats-service.js). nats-mqtt-server holds the
// certificate for both the MQTT port and the client port.
const (
	NatsSiteCASecret     = "nats-site-ca"
	NatsSiteServerSecret = "nats-site-server"
	NatsLocalCASecret    = "default-nats-local-ca"
	NatsMqttServerSecret = "nats-mqtt-server"
)

// legacyReplicasAnnotation was set by earlier operator versions, which recreated the server
// certificates when the replica count changed. Reissue removes it, so an operator that is
// rolled back recreates certificates with the names it expects.
const legacyReplicasAnnotation = "datasance.com/nats-replicas"

// Common names of the server certificates this operator issues.
const (
	siteServerSubject = "iofog-nats"
	mqttServerSubject = "iofog-nats-mqtt"
)

// controlPlaneKind is the owner kind of the Secrets this operator creates.
const controlPlaneKind = "ControlPlane"

// natsServerHosts returns the SANs of the hub server certificates: every hub pod (wildcard on
// the headless Service, so the replica count doesn't matter), the nats Service, and the external
// address (LoadBalancer or ingress host, or a comma-separated list) when there is one.
func natsServerHosts(headlessName, namespace, address string) []string {
	hosts := []string{
		fmt.Sprintf("*.%s.%s.svc.cluster.local", headlessName, namespace),
		fmt.Sprintf("%s.%s.svc.cluster.local", ClientServiceName, namespace),
	}
	for _, h := range strings.Split(address, ",") {
		if h = strings.TrimSpace(h); h != "" {
			hosts = append(hosts, h)
		}
	}
	return hosts
}

// natsClientHosts returns the SANs of the certificate for the client and MQTT ports. The
// loopback names are for clients in the hub pod itself.
func natsClientHosts(headlessName, namespace, address string) []string {
	return append(natsServerHosts(headlessName, namespace, address), "localhost", "127.0.0.1")
}

// TLSSecretChanges lists the NATS TLS Secrets the caller has to write.
type TLSSecretChanges struct {
	// Create holds Secrets that don't exist yet.
	Create []corev1.Secret
	// Update holds existing Secrets with a new certificate. Update them in place: hub pods
	// can't start while a Secret they mount is missing.
	Update []corev1.Secret
	// Uncovered maps a Secret that this operator doesn't manage to the names its certificate
	// should cover but doesn't.
	Uncovered map[string][]string
}

// EnsureNatsSecrets compares the NATS TLS Secrets in the namespace with what the hub needs:
// nats-site-ca, nats-site-server, default-nats-local-ca and nats-mqtt-server. Missing Secrets are
// generated. A server certificate made by this operator is reissued when its SANs differ from the
// wanted set, or when the CA Secret now holds another CA. Existing CAs and certificates made by
// someone else are never changed.
// address is the external host (LoadBalancer or ingress), empty when there is none.
func EnsureNatsSecrets(ctx context.Context, getSecret func(context.Context, types.NamespacedName, *corev1.Secret) error, namespace, instanceName, headlessName, address string, labels map[string]string) (*TLSSecretChanges, error) {
	changes := &TLSSecretChanges{Uncovered: map[string][]string{}}

	get := func(name string) (*corev1.Secret, error) {
		s := &corev1.Secret{}
		err := getSecret(ctx, types.NamespacedName{Name: name, Namespace: namespace}, s)
		if k8serrors.IsNotFound(err) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		return s, nil
	}
	create := func(name, subject string, hosts []string, ca *corev1.Secret) (*corev1.Secret, error) {
		s, err := util.GenerateSecret(name, subject, strings.Join(hosts, ","), 0, ca)
		if err != nil {
			return nil, err
		}
		s.Namespace = namespace
		s.Labels = labels
		changes.Create = append(changes.Create, s)
		return &s, nil
	}

	for _, pair := range []struct {
		caName, serverName, subject string
		hosts                       []string
	}{
		{NatsSiteCASecret, NatsSiteServerSecret, siteServerSubject, natsServerHosts(headlessName, namespace, address)},
		{NatsLocalCASecret, NatsMqttServerSecret, mqttServerSubject, natsClientHosts(headlessName, namespace, address)},
	} {
		ca, err := get(pair.caName)
		if err != nil {
			return nil, err
		}
		if ca == nil {
			if ca, err = create(pair.caName, pair.caName, []string{pair.caName}, nil); err != nil {
				return nil, err
			}
		}

		server, err := get(pair.serverName)
		if err != nil {
			return nil, err
		}
		if server == nil {
			if _, err := create(pair.serverName, pair.subject, pair.hosts, ca); err != nil {
				return nil, err
			}
			continue
		}
		if !isOperatorCertificate(server, instanceName, pair.subject) {
			if missing := uncoveredHosts(server, pair.hosts); len(missing) > 0 {
				changes.Uncovered[pair.serverName] = missing
			}
			continue
		}
		if certHasExactHosts(server, pair.hosts) && signedBy(server, ca) {
			continue
		}
		issued, err := util.GenerateSecret(pair.serverName, pair.subject, strings.Join(pair.hosts, ","), 0, ca)
		if err != nil {
			return nil, fmt.Errorf("reissue %s: %w", pair.serverName, err)
		}
		updated := server.DeepCopy()
		updated.Data = issued.Data
		delete(updated.Annotations, legacyReplicasAnnotation)
		changes.Update = append(changes.Update, *updated)
	}

	return changes, nil
}

// isOperatorCertificate reports whether this operator created the Secret for the ControlPlane and
// it still holds the operator's certificate. The subject tells it apart from a certificate that a
// user put into the operator's Secret. The owner is matched by name, not UID, so a Secret restored
// from a backup still counts.
func isOperatorCertificate(s *corev1.Secret, instanceName, subject string) bool {
	_, legacy := s.Annotations[legacyReplicasAnnotation]
	owner := metav1.GetControllerOf(s)
	if !legacy && (owner == nil || owner.Kind != controlPlaneKind || owner.Name != instanceName) {
		return false
	}
	cert, err := util.DecodeCertificate(s.Data[corev1.TLSCertKey])
	return err == nil && cert.Subject.CommonName == subject
}

// HubCertificateMissesAddress reports whether nats-site-server holds a certificate of this operator
// that clients of address would not accept, so it has to be reissued.
func HubCertificateMissesAddress(siteServer *corev1.Secret, instanceName, address string) bool {
	return isOperatorCertificate(siteServer, instanceName, siteServerSubject) &&
		len(uncoveredHosts(siteServer, []string{address})) > 0
}

// signedBy reports whether the CA in the Secret ca signed the certificate in s.
func signedBy(s, ca *corev1.Secret) bool {
	cert, err := util.DecodeCertificate(s.Data[corev1.TLSCertKey])
	if err != nil {
		return false
	}
	issuer, err := util.DecodeCertificate(ca.Data[corev1.TLSCertKey])
	return err == nil && cert.CheckSignatureFrom(issuer) == nil
}

// certHasExactHosts reports whether the SANs of the certificate in the Secret are exactly hosts.
func certHasExactHosts(s *corev1.Secret, hosts []string) bool {
	cert, err := util.DecodeCertificate(s.Data[corev1.TLSCertKey])
	if err != nil {
		return false
	}
	// GenerateSecret writes an IP address as both a DNS name and an IP, so compare sets.
	got := make(map[string]struct{})
	for _, name := range cert.DNSNames {
		got[normalizeHost(name)] = struct{}{}
	}
	for _, ip := range cert.IPAddresses {
		got[ip.String()] = struct{}{}
	}
	want := make(map[string]struct{})
	for _, h := range hosts {
		want[normalizeHost(h)] = struct{}{}
	}
	return maps.Equal(got, want)
}

// uncoveredHosts returns the hosts that a client would not accept the certificate for.
func uncoveredHosts(s *corev1.Secret, hosts []string) []string {
	cert, err := util.DecodeCertificate(s.Data[corev1.TLSCertKey])
	if err != nil {
		return hosts
	}
	var missing []string
	for _, h := range hosts {
		// A wildcard stands for the hub pods; a certificate that lists them one by one is fine.
		if cert.VerifyHostname(strings.Replace(h, "*", "nats-0", 1)) != nil {
			missing = append(missing, h)
		}
	}
	return missing
}

func normalizeHost(h string) string {
	h = strings.TrimSpace(h)
	if ip := net.ParseIP(h); ip != nil {
		return ip.String()
	}
	return h
}
