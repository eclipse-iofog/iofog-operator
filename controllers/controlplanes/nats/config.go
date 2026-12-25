package nats

import (
	"fmt"
	"strconv"
	"strings"
)

// Default NATS ports (aligned with Controller nats-hub-service.js).
const (
	DefaultServerPort  = 4222
	DefaultClusterPort = 6222
	DefaultLeafPort    = 7422
	DefaultMqttPort    = 8883
	DefaultHttpPort    = 8222
)

// Default JetStream storage sizes for NATS server.conf (max_file_store, max_memory_store).
// NATS uses decimal units: G, M, T, K (not Gi, Mi, Ti, Ki).
const (
	DefaultStorageSize     = "10G"
	DefaultMemoryStoreSize = "1G"
)

// DefaultStorageSizePVC is the default PVC size for JetStream file store; Kubernetes uses Gi/Mi.
const DefaultStorageSizePVC = "10Gi"

// ConfigMap and Secret names (ControlPlane namespace).
const (
	ConfigMapName       = "iofog-nats-config"
	JWTBundleCMName     = "iofog-nats-jwt-bundle"
	HeadlessServiceName = "nats-headless"
	ClientServiceName   = "nats"
	// ServerServiceName is the Service that earlier versions created for the plain client port.
	// The operator deletes it.
	ServerServiceName = "nats-server"
)

// ResolverAllowDeleteEnv is the hub container env var that sets resolver allow_delete in
// server.conf. nats-server can't reload a change to allow_delete, and every hub pod mounts
// the same ConfigMap. Taking the value from the pod template means a change rolls the
// StatefulSet one pod at a time; a literal value in the ConfigMap would make every pod's
// wrapper restart nats-server at the same moment.
const ResolverAllowDeleteEnv = "NATS_RESOLVER_ALLOW_DELETE"

// ClusterAdvertiseEnv is the hub container env var that sets cluster advertise in server.conf. The
// value differs per pod, and every hub pod mounts the same ConfigMap.
const ClusterAdvertiseEnv = "NATS_CLUSTER_ADVERTISE"

// PodClusterAdvertise returns the address that a hub pod gives other servers for its routes. It is
// the name in cluster.routes, so the certificate covers it and the other hub pods recognize their
// configured route. Without it, servers pass on the pod IP, which the certificate doesn't cover.
func PodClusterAdvertise(podName, namespace string) string {
	return fmt.Sprintf("%s.%s:%d", podName, podRouteHosts(HeadlessServiceName, namespace)[0], DefaultClusterPort)
}

// JetStream key secret name suffix: nats-jetstream-key-<controlplane-name>
func JetStreamKeySecretName(controlplaneName string) string {
	return "nats-jetstream-key-" + controlplaneName
}

// ToNatsSize converts a size string to NATS units (G, M, T, K). NATS does not support Gi, Mi, Ti, Ki.
// Use for max_file_store and max_memory_store in server.conf. Handles lower and upper case (e.g. 10gi, 10Gi -> 10G).
func ToNatsSize(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return s
	}
	lower := strings.ToLower(s)
	switch {
	case strings.HasSuffix(lower, "gi"):
		return s[:len(s)-2] + "G"
	case strings.HasSuffix(lower, "mi"):
		return s[:len(s)-2] + "M"
	case strings.HasSuffix(lower, "ti"):
		return s[:len(s)-2] + "T"
	case strings.HasSuffix(lower, "ki"):
		return s[:len(s)-2] + "K"
	}
	return s
}

// server.conf template. Placeholders: $NATS_SERVER_PORT$, $NATS_HTTP_PORT$,
// $OPERATOR_JWT$, $SYSTEM_ACCOUNT$, $JETSTREAM_DOMAIN$, $JETSTREAM_KEY$, $JETSTREAM_PREV_KEY$,
// $NATS_CLUSTER_ROUTES$, $NATS_TLS_DIR$, $NATS_CERT_NAME$, $NATS_MQTT_CERT_NAME$,
// $NATS_LEAF_PORT$, $NATS_LEAF_ADVERTISE$, $NATS_CLUSTER_PORT$, $NATS_MQTT_PORT$, $NATS_JWT_DIR$, $CONTROLLER_NAME$,
// $MAX_MEMORY_STORE$, $MAX_FILE_STORE$.
// $NATS_RESOLVER_ALLOW_DELETE and $NATS_CLUSTER_ADVERTISE are left in the file; nats-server reads
// them from the container env (see ResolverAllowDeleteEnv and ClusterAdvertiseEnv).
const serverConfTemplate = `port: $NATS_SERVER_PORT$
server_name: $SELFNAME
tls: {
  ca_file: "$NATS_TLS_DIR$/$NATS_MQTT_CERT_NAME$/ca.crt"
  cert_file: "$NATS_TLS_DIR$/$NATS_MQTT_CERT_NAME$/tls.crt"
  key_file: "$NATS_TLS_DIR$/$NATS_MQTT_CERT_NAME$/tls.key"
  timeout: "3s"
}
pid_file: /home/runner/run/nats.pid
http_port: $NATS_HTTP_PORT$

# Operator
operator = $OPERATOR_JWT$

# System account
system_account = $SYSTEM_ACCOUNT$

jetstream: {
  store_dir: /home/runner/data
  domain: $JETSTREAM_DOMAIN$
  max_memory_store: $MAX_MEMORY_STORE$
  max_file_store: $MAX_FILE_STORE$
  cipher: chachapoly
  key: "$JETSTREAM_KEY$"
  prev_encryption_key: "$JETSTREAM_PREV_KEY$"
}

cluster: {
  name: $CONTROLLER_NAME$
  port: $NATS_CLUSTER_PORT$
  no_advertise: true
  advertise: $NATS_CLUSTER_ADVERTISE
  routes: $NATS_CLUSTER_ROUTES$
  tls: {
    ca_file: "$NATS_TLS_DIR$/$NATS_CERT_NAME$/ca.crt"
    cert_file: "$NATS_TLS_DIR$/$NATS_CERT_NAME$/tls.crt"
    key_file: "$NATS_TLS_DIR$/$NATS_CERT_NAME$/tls.key"
    handshake_first: true
    verify: true
    timeout: "3s"
  }
}

leafnodes: {
  port: $NATS_LEAF_PORT$
$NATS_LEAF_ADVERTISE_LINE$  tls: {
    ca_file: "$NATS_TLS_DIR$/$NATS_CERT_NAME$/ca.crt"
    cert_file: "$NATS_TLS_DIR$/$NATS_CERT_NAME$/tls.crt"
    key_file: "$NATS_TLS_DIR$/$NATS_CERT_NAME$/tls.key"
    verify: true
	handshake_first: true
    timeout: "3s"
  }
}

mqtt: {
  port: $NATS_MQTT_PORT$
  tls: {
    ca_file: "$NATS_TLS_DIR$/$NATS_MQTT_CERT_NAME$/ca.crt"
    cert_file: "$NATS_TLS_DIR$/$NATS_MQTT_CERT_NAME$/tls.crt"
    key_file: "$NATS_TLS_DIR$/$NATS_MQTT_CERT_NAME$/tls.key"
    handshake_first: true
    timeout: "3s"
  }
}

resolver: {
  type: full
  dir: "$NATS_JWT_DIR$"
  allow_delete: $NATS_RESOLVER_ALLOW_DELETE
  interval: "2m"
}
`

// ServerConfParams holds values to fill into the server.conf template.
type ServerConfParams struct {
	ServerPort      int
	HttpPort        int
	OperatorJWT     string
	SystemAccount   string
	JetStreamDomain string
	JetStreamKey    string
	JetStreamPrev   string
	ClusterRoutes   string
	SSLDir          string
	CertName        string
	MqttCertName    string
	LeafPort        int
	LeafAdvertise   string
	ClusterPort     int
	MqttPort        int
	JWTDir          string
	ControllerName  string
	MaxMemoryStore  string
	MaxFileStore    string
}

// escapeConfString escapes double quotes in s for use inside a double-quoted NATS config value.
// Caller must wrap the result in quotes in the template (e.g. key: "$JETSTREAM_KEY$") so values
// that look like numbers (e.g. base64 "2E6...") or contain special characters are parsed as strings.
func escapeConfString(s string) string {
	return strings.ReplaceAll(s, `"`, `\"`)
}

// BuildServerConf returns server.conf content with placeholders replaced.
// SELFNAME is left as $SELFNAME so the NATS image can substitute from the pod's metadata.name (downward API).
func BuildServerConf(p ServerConfParams) string {
	leafAdvertiseLine := ""
	if p.LeafAdvertise != "" {
		leafAdvertiseLine = fmt.Sprintf("  advertise: %s\n", p.LeafAdvertise)
	}
	s := serverConfTemplate
	repl := []string{
		"$NATS_SERVER_PORT$", fmt.Sprintf("%d", p.ServerPort),
		"$NATS_HTTP_PORT$", fmt.Sprintf("%d", p.HttpPort),
		"$OPERATOR_JWT$", p.OperatorJWT,
		"$SYSTEM_ACCOUNT$", p.SystemAccount,
		"$JETSTREAM_DOMAIN$", p.JetStreamDomain,
		"$JETSTREAM_KEY$", escapeConfString(p.JetStreamKey),
		"$JETSTREAM_PREV_KEY$", escapeConfString(p.JetStreamPrev),
		"$NATS_CLUSTER_ROUTES$", p.ClusterRoutes,
		"$NATS_TLS_DIR$", p.SSLDir,
		"$NATS_CERT_NAME$", p.CertName,
		"$NATS_MQTT_CERT_NAME$", p.MqttCertName,
		"$NATS_LEAF_PORT$", fmt.Sprintf("%d", p.LeafPort),
		"$NATS_LEAF_ADVERTISE_LINE$", leafAdvertiseLine,
		"$NATS_CLUSTER_PORT$", fmt.Sprintf("%d", p.ClusterPort),
		"$NATS_MQTT_PORT$", fmt.Sprintf("%d", p.MqttPort),
		"$NATS_JWT_DIR$", p.JWTDir,
		"$CONTROLLER_NAME$", p.ControllerName,
		"$MAX_MEMORY_STORE$", p.MaxMemoryStore,
		"$MAX_FILE_STORE$", p.MaxFileStore,
	}
	return strings.NewReplacer(repl...).Replace(s)
}

// podRouteHosts returns the host suffixes of hub pod routes: the full name the operator writes,
// then the short name that earlier versions wrote.
func podRouteHosts(headlessName, namespace string) []string {
	return []string{fmt.Sprintf("%s.%s.svc.cluster.local", headlessName, namespace), headlessName}
}

// podRoutes returns the quoted route URLs of the hub pods. They use the full pod name because
// nats-server checks the route host against the peer's certificate, whose wildcard SAN only
// matches full names.
func podRoutes(headlessName, namespace string, replicas, clusterPort int) []string {
	routes := make([]string, replicas)
	for i := range routes {
		routes[i] = fmt.Sprintf(`"nats://nats-%d.%s:%d"`, i, podRouteHosts(headlessName, namespace)[0], clusterPort)
	}
	return routes
}

// ClusterRoutesFormat returns the NATS cluster routes as a YAML array string for server.conf.
// NATS expects routes to be an array, not a comma-separated string (avoids "interface {} is string, not []interface {}").
func ClusterRoutesFormat(headlessName, namespace string, replicas int) string {
	return "[" + strings.Join(podRoutes(headlessName, namespace, replicas, DefaultClusterPort), ", ") + "]"
}

// parseRoutesFromServerConf extracts the cluster.routes array from existing server.conf content.
// Returns nil if the routes line cannot be found or parsed (caller should fall back to ClusterRoutesFormat).
// Each returned string is a raw URL (e.g. "nats://nats-0.nats-headless:6222").
// Splits on comma and trims each segment so multiline or comma-without-space formats parse correctly.
func parseRoutesFromServerConf(serverConf string) []string {
	idx := strings.Index(serverConf, "routes:")
	if idx < 0 {
		return nil
	}
	rest := serverConf[idx+len("routes:"):]
	start := strings.Index(rest, "[")
	if start < 0 {
		return nil
	}
	end := strings.Index(rest[start:], "]")
	if end < 0 {
		return nil
	}
	inner := strings.TrimSpace(rest[start+1 : start+end])
	if inner == "" {
		return []string{}
	}
	var raw []string
	for _, s := range strings.Split(inner, ",") {
		s = strings.TrimSpace(s)
		s = strings.Trim(s, `"`)
		s = strings.TrimRight(s, ",")
		s = strings.TrimSpace(s)
		if s != "" {
			raw = append(raw, s)
		}
	}
	return raw
}

// isK8sOrdinalRoute returns true if the route URL is a hub pod route written by this or an
// earlier version of the operator.
func isK8sOrdinalRoute(route, headlessName, namespace string, clusterPort int) bool {
	rest, ok := strings.CutPrefix(route, "nats://nats-")
	if !ok {
		return false
	}
	for _, host := range podRouteHosts(headlessName, namespace) {
		if ordinal, ok := strings.CutSuffix(rest, fmt.Sprintf(".%s:%d", host, clusterPort)); ok {
			_, err := strconv.Atoi(ordinal)
			return err == nil
		}
	}
	return false
}

// ClusterRoutesMerge returns cluster routes for server.conf: hub pod routes for 0..replicas-1
// plus any existing other routes (e.g. controller-added agent nodes). If existingServerConf is
// empty or parsing fails, returns ClusterRoutesFormat(headlessName, namespace, replicas).
// Operator-managed routes are replaced (not appended); other routes are deduplicated.
func ClusterRoutesMerge(headlessName, namespace string, replicas int, clusterPort int, existingServerConf string) string {
	existing := parseRoutesFromServerConf(existingServerConf)
	if existing == nil {
		return ClusterRoutesFormat(headlessName, namespace, replicas)
	}
	routes := podRoutes(headlessName, namespace, replicas, clusterPort)
	seen := make(map[string]struct{})
	for _, r := range existing {
		// Normalize so misparsed pod routes are still classified correctly.
		norm := strings.TrimSpace(strings.TrimRight(strings.Trim(r, `"`), ","))
		if norm == "" || isK8sOrdinalRoute(norm, headlessName, namespace, clusterPort) {
			continue
		}
		if _, ok := seen[norm]; ok {
			continue
		}
		seen[norm] = struct{}{}
		routes = append(routes, `"`+norm+`"`)
	}
	return "[" + strings.Join(routes, ", ") + "]"
}
