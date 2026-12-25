package nats

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestBuildServerConf_OmitsLeafAdvertiseWhenEmpty(t *testing.T) {
	conf := BuildServerConf(ServerConfParams{
		ServerPort:     DefaultServerPort,
		HttpPort:       DefaultHttpPort,
		LeafPort:       DefaultLeafPort,
		LeafAdvertise:  "",
		ClusterPort:    DefaultClusterPort,
		MqttPort:       DefaultMqttPort,
		ClusterRoutes:  `["nats://nats-0.nats-headless:6222"]`,
		SSLDir:         "/etc/nats/certs",
		CertName:       "nats-site-server",
		MqttCertName:   "nats-mqtt-server",
		JWTDir:         "/home/runner/nats/jwt",
		ControllerName: "iofog",
		MaxMemoryStore: "512M",
		MaxFileStore:   "2G",
	})

	require.NotContains(t, conf[strings.Index(conf, "leafnodes: {"):], "  advertise:")
	require.Contains(t, conf, "leafnodes: {")
	require.Contains(t, conf, "port: 7422")
	require.Contains(t, conf, "no_advertise: true")
}

func TestBuildServerConf_IncludesLeafAdvertiseWhenSet(t *testing.T) {
	conf := BuildServerConf(ServerConfParams{
		ServerPort:     DefaultServerPort,
		HttpPort:       DefaultHttpPort,
		LeafPort:       DefaultLeafPort,
		LeafAdvertise:  "nats.example.com:7422",
		ClusterPort:    DefaultClusterPort,
		MqttPort:       DefaultMqttPort,
		ClusterRoutes:  `["nats://nats-0.nats-headless:6222"]`,
		SSLDir:         "/etc/nats/certs",
		CertName:       "nats-site-server",
		MqttCertName:   "nats-mqtt-server",
		JWTDir:         "/home/runner/nats/jwt",
		ControllerName: "iofog",
		MaxMemoryStore: "512M",
		MaxFileStore:   "2G",
	})

	require.Contains(t, conf, "  advertise: nats.example.com:7422")
	leafSection := conf[strings.Index(conf, "leafnodes: {"):]
	idxAdvertise := strings.Index(leafSection, "  advertise:")
	idxTLS := strings.Index(leafSection, "  tls: {")
	require.Greater(t, idxTLS, idxAdvertise)
}

// A hub pod must advertise the name that the other pods have in their routes. nats-server then
// doesn't dial the pod again by an address that the certificate doesn't cover.
func TestClusterAdvertise(t *testing.T) {
	conf := BuildServerConf(ServerConfParams{ClusterPort: DefaultClusterPort, ClusterRoutes: "[]"})
	cluster := conf[strings.Index(conf, "cluster: {"):strings.Index(conf, "leafnodes: {")]
	require.Contains(t, cluster, "  advertise: $"+ClusterAdvertiseEnv+"\n")

	advertise := PodClusterAdvertise("nats-1", "cp-ns")
	require.Equal(t, "nats-1.nats-headless.cp-ns.svc.cluster.local:6222", advertise)
	require.Contains(t, ClusterRoutesFormat(HeadlessServiceName, "cp-ns", 2), `"nats://`+advertise+`"`)
}

func TestBuildServerConf_ResolverAllowDeleteFromEnv(t *testing.T) {
	conf := BuildServerConf(ServerConfParams{
		ServerPort:     DefaultServerPort,
		HttpPort:       DefaultHttpPort,
		LeafPort:       DefaultLeafPort,
		ClusterPort:    DefaultClusterPort,
		MqttPort:       DefaultMqttPort,
		ClusterRoutes:  `["nats://nats-0.nats-headless:6222"]`,
		JWTDir:         "/home/runner/nats/jwt",
		ControllerName: "iofog",
	})

	resolver := conf[strings.Index(conf, "resolver: {"):]
	require.Contains(t, resolver, "  allow_delete: $"+ResolverAllowDeleteEnv+"\n")
	// A tombstone keeps a deleted account from coming back; hard_delete removes it.
	require.NotContains(t, conf, "hard_delete")
}

func TestBuildServerConf_ClientPortRequiresTLS(t *testing.T) {
	conf := BuildServerConf(ServerConfParams{
		ServerPort:    DefaultServerPort,
		ClusterRoutes: "[]",
		SSLDir:        "/etc/nats/certs",
		CertName:      "nats-site-server",
		MqttCertName:  "nats-mqtt-server",
	})

	require.Contains(t, conf, `
tls: {
  ca_file: "/etc/nats/certs/nats-mqtt-server/ca.crt"
  cert_file: "/etc/nats/certs/nats-mqtt-server/tls.crt"
  key_file: "/etc/nats/certs/nats-mqtt-server/tls.key"
`)
	require.NotContains(t, conf, "allow_non_tls")
}

func TestClusterRoutesMerge(t *testing.T) {
	const agent = "nats://edge-1.example.com:6222"
	full := func(i string) string {
		return `"nats://nats-` + i + `.nats-headless.cp-ns.svc.cluster.local:6222"`
	}

	for name, tc := range map[string]struct {
		existing string
		replicas int
		want     string
	}{
		"no config yet": {
			existing: "",
			replicas: 2,
			want:     "[" + full("0") + ", " + full("1") + "]",
		},
		"short names from an earlier version are replaced": {
			existing: `routes: ["nats://nats-0.nats-headless:6222", "nats://nats-1.nats-headless:6222", "` + agent + `"]`,
			replicas: 2,
			want:     "[" + full("0") + ", " + full("1") + `, "` + agent + `"]`,
		},
		"scale-down drops the removed pods": {
			existing: "routes: [" + full("0") + ", " + full("1") + ", " + full("2") + `, "` + agent + `"]`,
			replicas: 2,
			want:     "[" + full("0") + ", " + full("1") + `, "` + agent + `"]`,
		},
		"an agent whose name looks like a pod is kept": {
			existing: `routes: ["nats://nats-7.example.com:6222"]`,
			replicas: 2,
			want:     "[" + full("0") + ", " + full("1") + `, "nats://nats-7.example.com:6222"]`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			require.Equal(t, tc.want, ClusterRoutesMerge(HeadlessServiceName, "cp-ns", tc.replicas, DefaultClusterPort, tc.existing))
		})
	}
}
