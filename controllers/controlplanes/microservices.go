package controllers

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	cpv3 "github.com/eclipse-iofog/iofog-operator/v3/apis/controlplanes/v3"
	"github.com/eclipse-iofog/iofog-operator/v3/controllers/controlplanes/nats"
	"github.com/eclipse-iofog/iofog-operator/v3/controllers/controlplanes/router"
	"github.com/eclipse-iofog/iofog-operator/v3/internal/util"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/utils/ptr"
)

const (
	routerName                           = "router"
	controllerName                       = "controller"
	controllerCredentialsSecretName      = "controller-credentials"
	emailSecretKey                       = "email"
	passwordSecretKey                    = "password"
	controlllerAuthCredentialsSecretName = "controller-auth-credentials" //nolint:gosec
	controllerAuthModeSecretKey          = "auth-mode"
	controllerAuthIssuerURLSecretKey     = "auth-issuer-url"
	controllerAuthIssuerCASecretKey      = "auth-issuer-ca"
	controllerAuthClientIDSecretKey      = "auth-client-id"
	controllerAuthClientSecretSecretKey  = "auth-client-secret"
	controllerAuthBootstrapUserSecretKey = "auth-bootstrap-username"
	controllerAuthBootstrapPassSecretKey = "auth-bootstrap-password"
	controllerDBCredentialsSecretName    = "controller-db-credentials" //nolint:gosec
	controllerVaultCredentialsSecretName = "controller-vault-credentials"
	controllerDBUserSecretKey            = "username"
	controllerDBDBNameSecretKey          = "dbname"
	controllerDBPasswordSecretKey        = "password"
	controllerDBHostSecretKey            = "host"
	controllerDBPortSecretKey            = "port"
	controllerDBSSLSecretKey             = "ssl"
	controllerDBCACertSecretKey          = "ca"
)

type service struct {
	name               string
	loadBalancerAddr   string
	trafficPolicy      string
	serviceType        string
	serviceAnnotations map[string]string
	ports              []corev1.ServicePort
	// headless when true sets ClusterIP: None (for StatefulSet headless service)
	headless bool
}

type microservice struct {
	name                  string
	services              []service
	imagePullSecret       string
	replicas              int32
	containers            []container
	initContainers        []container
	labels                map[string]string
	annotations           map[string]string
	secrets               []corev1.Secret
	volumes               []corev1.Volume
	securityContext       *corev1.PodSecurityContext
	rbacRules             []rbacv1.PolicyRule
	mustRecreateOnRollout bool
	availableDelay        int32
	// isStatefulSet when true installs as StatefulSet instead of Deployment (e.g. NATS)
	isStatefulSet          bool
	statefulSetServiceName string // headless service name for StatefulSet (e.g. nats-headless)
	volumeClaimTemplates   []corev1.PersistentVolumeClaim
	// podTemplateAnnotations applied to StatefulSet pod template (e.g. kubectl.kubernetes.io/restartedAt for rollout)
	podTemplateAnnotations map[string]string
}

type container struct {
	name            string
	image           string
	imagePullPolicy string
	args            []string
	readinessProbe  *corev1.Probe
	livenessProbe   *corev1.Probe
	startupProbe    *corev1.Probe
	env             []corev1.EnvVar
	command         []string
	ports           []corev1.ContainerPort
	resources       corev1.ResourceRequirements
	volumeMounts    []corev1.VolumeMount
}

type controllerMicroserviceConfig struct {
	controllerName        string
	replicas              int32
	image                 string
	imagePullSecret       string
	serviceType           string
	serviceAnnotations    map[string]string
	externalTrafficPolicy string
	https                 *bool
	scheme                string
	secretName            string
	loadBalancerAddr      string
	auth                  *cpv3.Auth
	db                    *cpv3.Database
	events                *cpv3.Events
	routerImage           string
	natsImage             string
	natsEnabled           bool
	ecn                   string
	pidBaseDir            string
	publicUrl             string
	trustProxy            *bool
	consoleUrl            string
	consolePort           int
	logLevel              string
	vault                 *cpv3.Vault
	bootstrapPassword     string // resolved from inline password or passwordSecretRef; never logged
}

func buildControllerSecrets(namespace string, cfg *controllerMicroserviceConfig) []corev1.Secret {
	secrets := []corev1.Secret{
		{
			Type: corev1.SecretTypeOpaque,
			ObjectMeta: metav1.ObjectMeta{
				Namespace: namespace,
				Name:      controllerDBCredentialsSecretName,
			},
			StringData: map[string]string{
				controllerDBDBNameSecretKey:   cfg.db.DatabaseName,
				controllerDBHostSecretKey:     cfg.db.Host,
				controllerDBPortSecretKey:     strconv.Itoa(cfg.db.Port),
				controllerDBUserSecretKey:     cfg.db.User,
				controllerDBPasswordSecretKey: cfg.db.Password,
				controllerDBSSLSecretKey:      getSSLValue(cfg.db.SSL),
				controllerDBCACertSecretKey:   getCAValue(cfg.db.CA),
			},
		},
		{
			Type: corev1.SecretTypeOpaque,
			ObjectMeta: metav1.ObjectMeta{
				Namespace: namespace,
				Name:      controlllerAuthCredentialsSecretName,
			},
			StringData: authSecretStringData(cfg.auth, cfg.bootstrapPassword),
		},
	}
	if cfg.vault != nil {
		if vaultSec := buildVaultCredentialsSecret(namespace, cfg.vault); vaultSec != nil {
			secrets = append(secrets, *vaultSec)
		}
	}
	return secrets
}

func authSecretStringData(auth *cpv3.Auth, resolvedBootstrapPassword string) map[string]string {
	if auth == nil {
		return map[string]string{}
	}
	data := map[string]string{
		controllerAuthModeSecretKey: string(auth.Mode),
	}
	switch auth.Mode {
	case cpv3.AuthModeEmbedded:
		if auth.Bootstrap != nil {
			if auth.Bootstrap.Username != "" {
				data[controllerAuthBootstrapUserSecretKey] = auth.Bootstrap.Username
			}
			if password := effectiveBootstrapPassword(auth, resolvedBootstrapPassword); password != "" {
				data[controllerAuthBootstrapPassSecretKey] = password
			}
		}
		appendAuthClientSecretKeys(data, auth.Client)
	case cpv3.AuthModeExternal:
		if auth.IssuerUrl != "" {
			data[controllerAuthIssuerURLSecretKey] = auth.IssuerUrl
		}
		if issuerCa := strings.TrimSpace(auth.IssuerCa); issuerCa != "" {
			data[controllerAuthIssuerCASecretKey] = issuerCa
		}
		appendAuthClientSecretKeys(data, auth.Client)
	}
	return data
}

func appendAuthClientSecretKeys(data map[string]string, client *cpv3.AuthClient) {
	if client == nil {
		return
	}
	if client.ID != "" {
		data[controllerAuthClientIDSecretKey] = client.ID
	}
	if client.Secret != "" {
		data[controllerAuthClientSecretSecretKey] = client.Secret
	}
}

func appendAuthClientEnvFromSecret(env []corev1.EnvVar, client *cpv3.AuthClient) []corev1.EnvVar {
	if client == nil {
		return env
	}
	if client.ID != "" {
		env = append(env, corev1.EnvVar{
			Name:      "OIDC_CLIENT_ID",
			ValueFrom: authCredentialsSecretKeyRef(controllerAuthClientIDSecretKey),
		})
	}
	if client.Secret != "" {
		env = append(env, corev1.EnvVar{
			Name:      "OIDC_CLIENT_SECRET",
			ValueFrom: authCredentialsSecretKeyRef(controllerAuthClientSecretSecretKey),
		})
	}
	return env
}

func authCredentialsSecretKeyRef(key string) *corev1.EnvVarSource {
	return &corev1.EnvVarSource{
		SecretKeyRef: &corev1.SecretKeySelector{
			LocalObjectReference: corev1.LocalObjectReference{
				Name: controlllerAuthCredentialsSecretName,
			},
			Key: key,
		},
	}
}

func appendControllerAuthEnv(env []corev1.EnvVar, auth *cpv3.Auth, resolvedBootstrapPassword string) []corev1.EnvVar {
	if auth == nil {
		return env
	}
	env = append(env, corev1.EnvVar{
		Name:      "AUTH_MODE",
		ValueFrom: authCredentialsSecretKeyRef(controllerAuthModeSecretKey),
	})
	switch auth.Mode {
	case cpv3.AuthModeEmbedded:
		if auth.Bootstrap != nil && auth.Bootstrap.Username != "" {
			env = append(env, corev1.EnvVar{
				Name:      "OIDC_BOOTSTRAP_ADMIN_USERNAME",
				ValueFrom: authCredentialsSecretKeyRef(controllerAuthBootstrapUserSecretKey),
			})
		}
		if hasBootstrapPassword(auth, resolvedBootstrapPassword) {
			env = append(env, corev1.EnvVar{
				Name:      "OIDC_BOOTSTRAP_ADMIN_PASSWORD",
				ValueFrom: authCredentialsSecretKeyRef(controllerAuthBootstrapPassSecretKey),
			})
		}
		env = appendAuthClientEnvFromSecret(env, auth.Client)
	case cpv3.AuthModeExternal:
		if auth.IssuerUrl != "" {
			env = append(env, corev1.EnvVar{
				Name:      "OIDC_ISSUER_URL",
				ValueFrom: authCredentialsSecretKeyRef(controllerAuthIssuerURLSecretKey),
			})
		}
		if strings.TrimSpace(auth.IssuerCa) != "" {
			env = append(env, corev1.EnvVar{
				Name:      "OIDC_ISSUER_TLS_BASE64_CA",
				ValueFrom: authCredentialsSecretKeyRef(controllerAuthIssuerCASecretKey),
			})
		}
		env = appendAuthClientEnvFromSecret(env, auth.Client)
	}
	if auth.InsecureAllowHttp != nil {
		env = append(env, corev1.EnvVar{
			Name:  "AUTH_INSECURE_ALLOW_HTTP",
			Value: strconv.FormatBool(*auth.InsecureAllowHttp),
		})
	}
	if auth.InsecureAllowBootstrapLog != nil {
		env = append(env, corev1.EnvVar{
			Name:  "AUTH_INSECURE_ALLOW_BOOTSTRAP_LOG",
			Value: strconv.FormatBool(*auth.InsecureAllowBootstrapLog),
		})
	}
	if auth.ConsoleClient != "" {
		env = append(env, corev1.EnvVar{
			Name:  "OIDC_CONSOLE_CLIENT_ID",
			Value: auth.ConsoleClient,
		})
	}
	if auth.ConsoleClientEnabled != nil {
		env = append(env, corev1.EnvVar{
			Name:  "AUTH_CONSOLE_CLIENT_ENABLED",
			Value: strconv.FormatBool(*auth.ConsoleClientEnabled),
		})
	}
	if auth.RateLimit != nil {
		if auth.RateLimit.Enabled != nil {
			env = append(env, corev1.EnvVar{
				Name:  "AUTH_RATE_LIMIT_ENABLED",
				Value: strconv.FormatBool(*auth.RateLimit.Enabled),
			})
		}
		if auth.RateLimit.MaxRequestsPerWindow != 0 {
			env = append(env, corev1.EnvVar{
				Name:  "AUTH_RATE_LIMIT_MAX_REQUESTS",
				Value: strconv.Itoa(auth.RateLimit.MaxRequestsPerWindow),
			})
		}
		if auth.RateLimit.WindowMs != 0 {
			env = append(env, corev1.EnvVar{
				Name:  "AUTH_RATE_LIMIT_WINDOW_MS",
				Value: strconv.Itoa(auth.RateLimit.WindowMs),
			})
		}
	}
	if auth.SessionStore != nil {
		if auth.SessionStore.Type != "" {
			env = append(env, corev1.EnvVar{
				Name:  "AUTH_SESSION_STORE_TYPE",
				Value: auth.SessionStore.Type,
			})
		}
		if auth.SessionStore.TtlMs != 0 {
			env = append(env, corev1.EnvVar{
				Name:  "AUTH_SESSION_STORE_TTL_MS",
				Value: strconv.Itoa(auth.SessionStore.TtlMs),
			})
		}
		if auth.SessionStore.Secret != "" {
			env = append(env, corev1.EnvVar{
				Name:  "AUTH_SESSION_SECRET",
				Value: auth.SessionStore.Secret,
			})
		}
	}
	if auth.OidcTtl != nil {
		if auth.OidcTtl.InteractionTtlSeconds != 0 {
			env = append(env, corev1.EnvVar{
				Name:  "AUTH_OIDC_INTERACTION_TTL_SECONDS",
				Value: strconv.Itoa(auth.OidcTtl.InteractionTtlSeconds),
			})
		}
		if auth.OidcTtl.GrantTtlSeconds != 0 {
			env = append(env, corev1.EnvVar{
				Name:  "AUTH_OIDC_GRANT_TTL_SECONDS",
				Value: strconv.Itoa(auth.OidcTtl.GrantTtlSeconds),
			})
		}
		if auth.OidcTtl.SessionTtlSeconds != 0 {
			env = append(env, corev1.EnvVar{
				Name:  "AUTH_OIDC_SESSION_TTL_SECONDS",
				Value: strconv.Itoa(auth.OidcTtl.SessionTtlSeconds),
			})
		}
		if auth.OidcTtl.IdTokenTtlSeconds != 0 {
			env = append(env, corev1.EnvVar{
				Name:  "AUTH_OIDC_ID_TOKEN_TTL_SECONDS",
				Value: strconv.Itoa(auth.OidcTtl.IdTokenTtlSeconds),
			})
		}
	}
	if auth.TokenTtl != nil {
		if auth.TokenTtl.AccessTokenTtlSeconds != 0 {
			env = append(env, corev1.EnvVar{
				Name:  "AUTH_ACCESS_TOKEN_TTL_SECONDS",
				Value: strconv.Itoa(auth.TokenTtl.AccessTokenTtlSeconds),
			})
		}
		if auth.TokenTtl.RefreshTokenTtlSeconds != 0 {
			env = append(env, corev1.EnvVar{
				Name:  "AUTH_REFRESH_TOKEN_TTL_SECONDS",
				Value: strconv.Itoa(auth.TokenTtl.RefreshTokenTtlSeconds),
			})
		}
	}
	return env
}

func appendControllerServerEnv(env []corev1.EnvVar, cfg *controllerMicroserviceConfig) []corev1.EnvVar {
	if cfg.publicUrl != "" {
		env = append(env, corev1.EnvVar{Name: "CONTROLLER_PUBLIC_URL", Value: cfg.publicUrl})
	}
	if cfg.trustProxy != nil {
		env = append(env, corev1.EnvVar{Name: "TRUST_PROXY", Value: strconv.FormatBool(*cfg.trustProxy)})
	}
	if cfg.consoleUrl != "" {
		env = append(env, corev1.EnvVar{Name: "CONSOLE_URL", Value: cfg.consoleUrl})
	}
	if cfg.consolePort != 0 {
		env = append(env, corev1.EnvVar{Name: "CONSOLE_PORT", Value: strconv.Itoa(cfg.consolePort)})
	}
	return env
}

// buildVaultCredentialsSecret returns a Secret containing provider-specific vault config for the controller. Keys match what we use in SecretKeyRef (address, token, mount for hashicorp; etc.).
func buildVaultCredentialsSecret(namespace string, v *cpv3.Vault) *corev1.Secret {
	if v == nil {
		return nil
	}
	data := make(map[string]string)
	switch {
	case v.Hashicorp != nil:
		data["address"] = v.Hashicorp.Address
		data["token"] = v.Hashicorp.Token
		data["mount"] = v.Hashicorp.Mount
	case v.Aws != nil:
		data["region"] = v.Aws.Region
		data["accessKeyId"] = v.Aws.AccessKeyId
		data["accessKey"] = v.Aws.AccessKey
	case v.Azure != nil:
		data["url"] = v.Azure.URL
		data["tenantId"] = v.Azure.TenantId
		data["clientId"] = v.Azure.ClientId
		data["clientSecret"] = v.Azure.ClientSecret
	case v.Google != nil:
		data["projectId"] = v.Google.ProjectId
		data["credentials"] = v.Google.Credentials
	default:
		return nil
	}
	return &corev1.Secret{
		Type: corev1.SecretTypeOpaque,
		ObjectMeta: metav1.ObjectMeta{
			Namespace: namespace,
			Name:      controllerVaultCredentialsSecretName,
		},
		StringData: data,
	}
}

func filterControllerConfig(cfg *controllerMicroserviceConfig) {
	if cfg.replicas == 0 {
		cfg.replicas = 1
	}

	if cfg.image == "" {
		cfg.image = util.GetControllerImage()
	}

	if cfg.routerImage == "" {
		cfg.routerImage = util.GetRouterImage()
	}

	if cfg.natsImage == "" {
		cfg.natsImage = util.GetNatsImage()
	}

	if cfg.serviceType == "" {
		cfg.serviceType = string(corev1.ServiceTypeLoadBalancer)
	}

	if cfg.pidBaseDir == "" {
		cfg.pidBaseDir = "/home/runner"
	}

	if cfg.https == nil || !*cfg.https {
		cfg.scheme = "http"
	} else {
		cfg.scheme = "https"
	}

	if cfg.logLevel == "" {
		cfg.logLevel = "info"
	}

	if cfg.consolePort == 0 {
		cfg.consolePort = defaultControllerConsolePort
	}
}

func controllerReadinessProbe(cfg *controllerMicroserviceConfig) *corev1.Probe {
	probe := &corev1.Probe{
		InitialDelaySeconds: 10,
		TimeoutSeconds:      10,
		PeriodSeconds:       5,
		FailureThreshold:    2,
	}

	if cfg.https != nil && *cfg.https {
		statusURL := fmt.Sprintf("https://127.0.0.1:%d/api/v3/status", controllerAPIPort)
		probe.ProbeHandler = corev1.ProbeHandler{
			Exec: &corev1.ExecAction{
				Command: []string{"curl", "-sfk", statusURL},
			},
		}
		return probe
	}

	probe.ProbeHandler = corev1.ProbeHandler{
		HTTPGet: &corev1.HTTPGetAction{
			Path:   "/api/v3/status",
			Port:   intstr.FromInt(controllerAPIPort),
			Scheme: corev1.URISchemeHTTP,
		},
	}
	return probe
}

func getControllerPort(msvc *microservice) (int, error) {
	if len(msvc.services) == 0 || len(msvc.services[0].ports) == 0 {
		return 0, errors.New("controller microservice does not have requisite ports")
	}

	return int(msvc.services[0].ports[0].Port), nil
}

func newControllerMicroservice(namespace string, cfg *controllerMicroserviceConfig) *microservice {
	filterControllerConfig(cfg)

	msvc := &microservice{
		availableDelay: 5,
		name:           "controller",
		labels:         util.ComponentLabel("controller"),
		rbacRules: []rbacv1.PolicyRule{
			{
				Verbs:     []string{"get", "list", "watch", "create", "update", "patch", "delete"},
				APIGroups: []string{""},
				Resources: []string{"configmaps"},
			},
			{
				Verbs:     []string{"get", "list", "watch"},
				APIGroups: []string{""},
				Resources: []string{"secrets"},
			},
			{
				Verbs:     []string{"get", "list", "watch", "create", "update", "patch", "delete"},
				APIGroups: []string{""},
				Resources: []string{"services"},
			},
			{
				Verbs:     []string{"get", "list", "watch"},
				APIGroups: []string{"apps"},
				Resources: []string{"statefulsets"},
			},
			{
				Verbs:         []string{"update", "patch"},
				APIGroups:     []string{"apps"},
				Resources:     []string{"statefulsets"},
				ResourceNames: []string{"nats"},
			},
		},
		imagePullSecret: cfg.imagePullSecret,
		replicas:        cfg.replicas,
		services: []service{
			{
				name:               "controller",
				serviceType:        cfg.serviceType,
				serviceAnnotations: cfg.serviceAnnotations,
				trafficPolicy:      getTrafficPolicy(cfg.serviceType, cfg.externalTrafficPolicy),
				loadBalancerAddr:   cfg.loadBalancerAddr,
				ports: []corev1.ServicePort{
					{
						Name:       "controller-api",
						Port:       controllerAPIPort,
						TargetPort: intstr.FromInt(controllerAPIPort),
						Protocol:   corev1.ProtocolTCP,
					},
					{
						Name:       controllerConsolePortName,
						Port:       controllerConsoleServicePort,
						TargetPort: intstr.FromInt(cfg.consolePort),
						Protocol:   corev1.ProtocolTCP,
					},
				},
			},
		},
		secrets: buildControllerSecrets(namespace, cfg),
		volumes: []corev1.Volume{},
		securityContext: &corev1.PodSecurityContext{
			RunAsUser:  ptr.To[int64](10000), // UID
			RunAsGroup: ptr.To[int64](10000), // GID
			FSGroup:    ptr.To[int64](10000), // FSGroup
		},
		containers: []container{
			{
				name:            "controller",
				image:           cfg.image,
				imagePullPolicy: "Always",
				readinessProbe:  controllerReadinessProbe(cfg),
				volumeMounts:    []corev1.VolumeMount{},
				env: []corev1.EnvVar{
					{
						Name:  "DB_PROVIDER",
						Value: cfg.db.Provider,
					},
					{
						Name: "DB_NAME",
						ValueFrom: &corev1.EnvVarSource{
							SecretKeyRef: &corev1.SecretKeySelector{
								LocalObjectReference: corev1.LocalObjectReference{
									Name: controllerDBCredentialsSecretName,
								},
								Key: controllerDBDBNameSecretKey,
							},
						},
					},
					{
						Name: "DB_USERNAME",
						ValueFrom: &corev1.EnvVarSource{
							SecretKeyRef: &corev1.SecretKeySelector{
								LocalObjectReference: corev1.LocalObjectReference{
									Name: controllerDBCredentialsSecretName,
								},
								Key: controllerDBUserSecretKey,
							},
						},
					},
					{
						Name: "DB_PASSWORD",
						ValueFrom: &corev1.EnvVarSource{
							SecretKeyRef: &corev1.SecretKeySelector{
								LocalObjectReference: corev1.LocalObjectReference{
									Name: controllerDBCredentialsSecretName,
								},
								Key: controllerDBPasswordSecretKey,
							},
						},
					},
					{
						Name: "DB_HOST",
						ValueFrom: &corev1.EnvVarSource{
							SecretKeyRef: &corev1.SecretKeySelector{
								LocalObjectReference: corev1.LocalObjectReference{
									Name: controllerDBCredentialsSecretName,
								},
								Key: controllerDBHostSecretKey,
							},
						},
					},
					{
						Name: "DB_PORT",
						ValueFrom: &corev1.EnvVarSource{
							SecretKeyRef: &corev1.SecretKeySelector{
								LocalObjectReference: corev1.LocalObjectReference{
									Name: controllerDBCredentialsSecretName,
								},
								Key: controllerDBPortSecretKey,
							},
						},
					},
					{
						Name: "DB_USE_SSL",
						ValueFrom: &corev1.EnvVarSource{
							SecretKeyRef: &corev1.SecretKeySelector{
								LocalObjectReference: corev1.LocalObjectReference{
									Name: controllerDBCredentialsSecretName,
								},
								Key: controllerDBSSLSecretKey,
							},
						},
					},
					{
						Name: "DB_SSL_CA",
						ValueFrom: &corev1.EnvVarSource{
							SecretKeyRef: &corev1.SecretKeySelector{
								LocalObjectReference: corev1.LocalObjectReference{
									Name: controllerDBCredentialsSecretName,
								},
								Key: controllerDBCACertSecretKey,
							},
						},
					},
					{
						Name:  "CONTROL_PLANE",
						Value: "Kubernetes",
					},
					{
						Name:  "CONTROLLER_NAME",
						Value: cfg.controllerName,
					},
					{
						Name:  "CONTROLLER_NAMESPACE",
						Value: namespace,
					},
					{
						Name:  "ROUTER_IMAGE_1",
						Value: cfg.routerImage,
					},
					{
						Name:  "ROUTER_IMAGE_2",
						Value: cfg.routerImage,
					},
					{
						Name:  "ROUTER_IMAGE_3",
						Value: cfg.routerImage,
					},
					{
						Name:  "ROUTER_IMAGE_4",
						Value: cfg.routerImage,
					},
					{
						Name:  "NATS_ENABLED",
						Value: strconv.FormatBool(cfg.natsEnabled),
					},
					{
						Name:  "NATS_IMAGE_1",
						Value: cfg.natsImage,
					},
					{
						Name:  "NATS_IMAGE_2",
						Value: cfg.natsImage,
					},
					{
						Name:  "NATS_IMAGE_3",
						Value: cfg.natsImage,
					},
					{
						Name:  "NATS_IMAGE_4",
						Value: cfg.natsImage,
					},
					{
						Name:  "ECN_NAME",
						Value: cfg.ecn,
					},
					{
						Name:  "PID_BASE",
						Value: cfg.pidBaseDir,
					},
					{
						Name:  "LOG_LEVEL",
						Value: cfg.logLevel,
					},
				},
				// resources: corev1.ResourceRequirements{
				// 	Limits: corev1.ResourceList{
				// 		"cpu":    resource.MustParse("1800m"),
				// 		"memory": resource.MustParse("3Gi"),
				// 	},
				// 	Requests: corev1.ResourceList{
				// 		"cpu":    resource.MustParse("400m"),
				// 		"memory": resource.MustParse("1Gi"),
				// 	},
				// },
			},
		},
	}

	// Add PVC details if no external DB provided
	if cfg.db.Host == "" {
		msvc.mustRecreateOnRollout = true
		msvc.volumes = append(msvc.volumes, corev1.Volume{
			Name: "controller-sqlite",
			VolumeSource: corev1.VolumeSource{
				PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{
					ClaimName: "controller-sqlite",
					ReadOnly:  false,
				},
			},
		})

		msvc.containers[0].volumeMounts = append(msvc.containers[0].volumeMounts, corev1.VolumeMount{
			Name:      "controller-sqlite",
			MountPath: "/home/runner/.npm-global/lib/node_modules/controller/src/data/sqlite_files/",
			// SubPath:   "prod_database.sqlite",
		})
	}

	// Add TLS secret details if type is https and secretname is provided
	if cfg.https != nil && *cfg.https {
		msvc.volumes = append(msvc.volumes, corev1.Volume{
			Name: "controller-cert",
			VolumeSource: corev1.VolumeSource{
				Secret: &corev1.SecretVolumeSource{
					SecretName: cfg.secretName,
				},
			},
		})

		msvc.containers[0].volumeMounts = append(msvc.containers[0].volumeMounts, corev1.VolumeMount{
			Name:      "controller-cert",
			MountPath: "/etc/iofog/controller-cert/",
		})

		msvc.containers[0].env = append(msvc.containers[0].env, corev1.EnvVar{
			Name:  "SERVER_DEV_MODE",
			Value: "false",
		})

		msvc.containers[0].env = append(msvc.containers[0].env, corev1.EnvVar{
			Name:  "TLS_PATH_CERT",
			Value: "/etc/iofog/controller-cert/tls.crt",
		})

		msvc.containers[0].env = append(msvc.containers[0].env, corev1.EnvVar{
			Name:  "TLS_PATH_KEY",
			Value: "/etc/iofog/controller-cert/tls.key",
		})

		msvc.containers[0].env = append(msvc.containers[0].env, corev1.EnvVar{
			Name:  "TLS_PATH_INTERMEDIATE_CERT",
			Value: "/etc/iofog/controller-cert/ca.crt",
		})

	}

	// Add Events environment variables only if events were explicitly configured
	if cfg.events != nil && cfg.events.AuditEnabled != nil {
		// Always set EVENT_AUDIT_ENABLED (true or false)
		msvc.containers[0].env = append(msvc.containers[0].env, corev1.EnvVar{
			Name:  "EVENT_AUDIT_ENABLED",
			Value: strconv.FormatBool(*cfg.events.AuditEnabled),
		})

		// Set optional fields only if audit is enabled
		if *cfg.events.AuditEnabled {
			if cfg.events.RetentionDays != 0 {
				msvc.containers[0].env = append(msvc.containers[0].env, corev1.EnvVar{
					Name:  "EVENT_RETENTION_DAYS",
					Value: strconv.Itoa(cfg.events.RetentionDays),
				})
			}
			if cfg.events.CleanupInterval != 0 {
				msvc.containers[0].env = append(msvc.containers[0].env, corev1.EnvVar{
					Name:  "EVENT_CLEANUP_INTERVAL",
					Value: strconv.Itoa(cfg.events.CleanupInterval),
				})
			}
		}

		// Set EVENT_CAPTURE_IP_ADDRESS if explicitly configured
		if cfg.events.CaptureIpAddress != nil {
			msvc.containers[0].env = append(msvc.containers[0].env, corev1.EnvVar{
				Name:  "EVENT_CAPTURE_IP_ADDRESS",
				Value: strconv.FormatBool(*cfg.events.CaptureIpAddress),
			})
		}
	}

	// Vault: optional. When configured, set VAULT_* env from spec and from operator-created Secret (provider-specific).
	if cfg.vault != nil {
		enabled := true
		if cfg.vault.Enabled != nil {
			enabled = *cfg.vault.Enabled
		}
		msvc.containers[0].env = append(msvc.containers[0].env, corev1.EnvVar{
			Name:  "VAULT_ENABLED",
			Value: strconv.FormatBool(enabled),
		})
		if cfg.vault.Provider != "" {
			msvc.containers[0].env = append(msvc.containers[0].env, corev1.EnvVar{
				Name:  "VAULT_PROVIDER",
				Value: cfg.vault.Provider,
			})
		}
		if cfg.vault.BasePath != "" {
			basePath := strings.ReplaceAll(cfg.vault.BasePath, "$namespace", namespace)
			msvc.containers[0].env = append(msvc.containers[0].env, corev1.EnvVar{
				Name:  "VAULT_BASE_PATH",
				Value: basePath,
			})
		}
		// Provider-specific env vars from the operator-created Secret (keys: address, token, mount; region, accessKeyId, accessKey; etc.)
		switch {
		case cfg.vault.Hashicorp != nil:
			msvc.containers[0].env = append(msvc.containers[0].env,
				corev1.EnvVar{Name: "VAULT_HASHICORP_ADDRESS", ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: controllerVaultCredentialsSecretName}, Key: "address"}}},
				corev1.EnvVar{Name: "VAULT_HASHICORP_TOKEN", ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: controllerVaultCredentialsSecretName}, Key: "token"}}},
				corev1.EnvVar{Name: "VAULT_HASHICORP_MOUNT", ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: controllerVaultCredentialsSecretName}, Key: "mount"}}},
			)
		case cfg.vault.Aws != nil:
			msvc.containers[0].env = append(msvc.containers[0].env,
				corev1.EnvVar{Name: "VAULT_AWS_REGION", ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: controllerVaultCredentialsSecretName}, Key: "region"}}},
				corev1.EnvVar{Name: "VAULT_AWS_ACCESS_KEY_ID", ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: controllerVaultCredentialsSecretName}, Key: "accessKeyId"}}},
				corev1.EnvVar{Name: "VAULT_AWS_ACCESS_KEY", ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: controllerVaultCredentialsSecretName}, Key: "accessKey"}}},
			)
		case cfg.vault.Azure != nil:
			msvc.containers[0].env = append(msvc.containers[0].env,
				corev1.EnvVar{Name: "VAULT_AZURE_URL", ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: controllerVaultCredentialsSecretName}, Key: "url"}}},
				corev1.EnvVar{Name: "VAULT_AZURE_TENANT_ID", ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: controllerVaultCredentialsSecretName}, Key: "tenantId"}}},
				corev1.EnvVar{Name: "VAULT_AZURE_CLIENT_ID", ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: controllerVaultCredentialsSecretName}, Key: "clientId"}}},
				corev1.EnvVar{Name: "VAULT_AZURE_CLIENT_SECRET", ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: controllerVaultCredentialsSecretName}, Key: "clientSecret"}}},
			)
		case cfg.vault.Google != nil:
			msvc.containers[0].env = append(msvc.containers[0].env,
				corev1.EnvVar{Name: "VAULT_GOOGLE_PROJECT_ID", ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: controllerVaultCredentialsSecretName}, Key: "projectId"}}},
				corev1.EnvVar{Name: "VAULT_GOOGLE_CREDENTIALS", ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: controllerVaultCredentialsSecretName}, Key: "credentials"}}},
			)
		}
	}

	msvc.containers[0].env = appendControllerAuthEnv(msvc.containers[0].env, cfg.auth, cfg.bootstrapPassword)
	msvc.containers[0].env = appendControllerServerEnv(msvc.containers[0].env, cfg)

	return msvc
}

type routerMicroserviceConfig struct {
	image                 string
	imagePullSecret       string
	serviceType           string
	serviceAnnotations    map[string]string
	externalTrafficPolicy string
	siteCA                string
	localCA               string
	siteSecret            string
	localSecret           string
	ha                    bool
}

func filterRouterConfig(cfg routerMicroserviceConfig) routerMicroserviceConfig {
	if cfg.image == "" {
		cfg.image = util.GetRouterImage()
	}

	if cfg.serviceType == "" {
		cfg.serviceType = string(corev1.ServiceTypeLoadBalancer)
	}

	if cfg.siteSecret == "" {
		cfg.siteSecret = "router-site-server"
	}

	if cfg.localSecret == "" {
		cfg.localSecret = "router-local-server"
	}

	if cfg.siteCA == "" {
		cfg.siteCA = "router-site-ca"
	}

	if cfg.localCA == "" {
		cfg.localCA = "default-router-local-ca"
	}

	return cfg
}

func newRouterMicroservice(cfg routerMicroserviceConfig) *microservice {
	cfg = filterRouterConfig(cfg)

	return &microservice{
		name: routerName,
		labels: mergeLabels(map[string]string{
			"application":          "interior-router",
			"skupper.io/component": "router",
			"skupper.io/type":      "site",
		}, util.ComponentLabel(routerName)),
		annotations: map[string]string{
			"prometheus.io/port":   "9090",
			"prometheus.io/scrape": "true",
		},
		services: []service{
			{
				name:               "router",
				serviceType:        cfg.serviceType,
				serviceAnnotations: cfg.serviceAnnotations,
				trafficPolicy:      getTrafficPolicy(cfg.serviceType, cfg.externalTrafficPolicy),
				ports: []corev1.ServicePort{
					{
						Name:       "router-message",
						Port:       router.MessagePort,
						TargetPort: intstr.FromInt(router.MessagePort),
						Protocol:   corev1.Protocol("TCP"),
					},
					{
						Name:       "router-interior",
						Port:       router.InteriorPort,
						TargetPort: intstr.FromInt(router.InteriorPort),
						Protocol:   corev1.Protocol("TCP"),
					},
					{
						Name:       "router-edge",
						Port:       router.EdgePort,
						TargetPort: intstr.FromInt(router.EdgePort),
						Protocol:   corev1.Protocol("TCP"),
					},
				},
			},
			// {
			// 	name:          "router-internal",
			// 	serviceType:   "ClusterIP",
			// 	trafficPolicy: getTrafficPolicy("ClusterIP"),
			// 	ports: []corev1.ServicePort{
			// 		{
			// 			Name:       "router-internal",
			// 			Port:       5672,
			// 			TargetPort: intstr.FromInt(5672),
			// 			Protocol:   corev1.Protocol("TCP"),
			// 		},
			// 	},
			// },
		},
		imagePullSecret: cfg.imagePullSecret,
		replicas:        1,
		rbacRules: []rbacv1.PolicyRule{
			{
				Verbs:     []string{"get", "list", "watch"},
				APIGroups: []string{""},
				Resources: []string{"pods"},
			},
			{
				Verbs:     []string{"get", "list", "watch"},
				APIGroups: []string{""},
				Resources: []string{"configmaps"},
			},
			{
				Verbs:     []string{"get", "list", "watch"},
				APIGroups: []string{""},
				Resources: []string{"secrets"},
			},
			{
				Verbs:     []string{"get", "list", "watch", "create", "update", "patch", "delete"},
				APIGroups: []string{"coordination.k8s.io"},
				Resources: []string{"leases"},
			},
			{
				Verbs:     []string{"get"},
				APIGroups: []string{"apps"},
				Resources: []string{"deployments"},
			},
			{
				Verbs:     []string{"get", "list", "watch"},
				APIGroups: []string{""},
				Resources: []string{"services"},
			},
		},
		volumes: []corev1.Volume{
			{
				Name: "iofog-router-config",
				VolumeSource: corev1.VolumeSource{
					ConfigMap: &corev1.ConfigMapVolumeSource{
						LocalObjectReference: corev1.LocalObjectReference{Name: "iofog-router"},
						Items: []corev1.KeyToPath{
							{Key: "skrouterd.json", Path: "skrouterd.json"},
						},
					},
				},
			},
			{
				Name: "router-site-server",
				VolumeSource: corev1.VolumeSource{
					Secret: &corev1.SecretVolumeSource{
						SecretName: "router-site-server",
					},
				},
			},
			{
				Name: "router-local-server",
				VolumeSource: corev1.VolumeSource{
					Secret: &corev1.SecretVolumeSource{
						SecretName: "router-local-server",
					},
				},
			},
		},
		containers: []container{
			{
				name:            routerName,
				image:           cfg.image,
				imagePullPolicy: "Always",
				command: []string{
					"/home/skrouterd/bin/router",
				},
				ports: []corev1.ContainerPort{
					{
						Name:          "amqps",
						ContainerPort: 5671,
						Protocol:      corev1.ProtocolTCP,
					},
					{
						Name:          "http",
						ContainerPort: 9090,
						Protocol:      corev1.ProtocolTCP,
					},
					{
						Name:          "inter-router",
						ContainerPort: 55671,
						Protocol:      corev1.ProtocolTCP,
					},
					{
						Name:          "edge",
						ContainerPort: 45671,
						Protocol:      corev1.ProtocolTCP,
					},
				},
				readinessProbe: &corev1.Probe{
					ProbeHandler: corev1.ProbeHandler{
						HTTPGet: &corev1.HTTPGetAction{
							Port:   intstr.FromInt(9090),
							Path:   "/healthz",
							Scheme: corev1.URISchemeHTTP,
						},
					},
					InitialDelaySeconds: 1,
					TimeoutSeconds:      1,
					PeriodSeconds:       10,
					FailureThreshold:    3,
					SuccessThreshold:    1,
				},
				livenessProbe: &corev1.Probe{
					ProbeHandler: corev1.ProbeHandler{
						HTTPGet: &corev1.HTTPGetAction{
							Port:   intstr.FromInt(9090),
							Path:   "/healthz",
							Scheme: corev1.URISchemeHTTP,
						},
					},
					InitialDelaySeconds: 60,
					TimeoutSeconds:      1,
					PeriodSeconds:       10,
					FailureThreshold:    3,
					SuccessThreshold:    1,
				},
				env: []corev1.EnvVar{
					{
						Name:  "APPLICATION_NAME",
						Value: routerName,
					},
					{
						Name:  "QDROUTERD_AUTO_MESH_DISCOVERY",
						Value: "QUERY",
					},
					{
						Name:  "QDROUTERD_CONF",
						Value: "/tmp/skrouterd.json",
					},
					{
						Name:  "QDROUTERD_CONF_TYPE",
						Value: "json",
					},
					{
						Name:  "SSL_PROFILE_PATH",
						Value: "/etc/skupper-router-certs",
					},
					{
						Name:  "SKUPPER_SITE_ID",
						Value: "default-router",
					},
					{
						Name:  "SKUPPER_PLATFORM",
						Value: "kubernetes",
					},
					{
						Name: "POD_NAMESPACE",
						ValueFrom: &corev1.EnvVarSource{
							FieldRef: &corev1.ObjectFieldSelector{
								FieldPath: "metadata.namespace",
							},
						},
					},
					{
						Name: "POD_IP",
						ValueFrom: &corev1.EnvVarSource{
							FieldRef: &corev1.ObjectFieldSelector{
								FieldPath: "status.podIP",
							},
						},
					},
				},
				volumeMounts: []corev1.VolumeMount{
					{
						Name:      "iofog-router-config",
						MountPath: "/tmp",
					},
					{
						Name:      "router-site-server",
						MountPath: "/etc/skupper-router-certs/router-site-server",
					},
					{
						Name:      "router-local-server",
						MountPath: "/etc/skupper-router-certs/router-local-server",
					},
				},
			},
		},
	}
}

// newRouterMicroservices creates router microservices based on HA configuration
func newRouterMicroservices(cfg routerMicroserviceConfig) []*microservice {
	cfg = filterRouterConfig(cfg)

	var microservices []*microservice

	// Always create the primary router
	primaryRouter := newRouterMicroservice(cfg)
	microservices = append(microservices, primaryRouter)

	// Create secondary router if HA is enabled
	if cfg.ha {
		secondaryRouter := newRouterMicroserviceWithName(cfg, "router-2")
		microservices = append(microservices, secondaryRouter)
	}

	return microservices
}

type natsMicroserviceConfig struct {
	image                       string
	imagePullSecret             string
	replicas                    int32
	storageSize                 string
	storageClassName            string
	jetStreamKeySecret          string
	serviceType                 string
	serviceAnnotations          map[string]string
	externalTrafficPolicy       string
	serverServiceType           string
	serverServiceAnnotations    map[string]string
	serverExternalTrafficPolicy string
}

func newNatsMicroservice(cfg natsMicroserviceConfig) *microservice {
	// Headless: all ports (StatefulSet pod discovery: nats-0.nats-headless, etc.).
	headlessPorts := []corev1.ServicePort{
		{Name: "cluster", Port: int32(nats.DefaultClusterPort), TargetPort: intstr.FromInt(nats.DefaultClusterPort)},
		{Name: "leaf", Port: int32(nats.DefaultLeafPort), TargetPort: intstr.FromInt(nats.DefaultLeafPort)},
		{Name: "mqtt", Port: int32(nats.DefaultMqttPort), TargetPort: intstr.FromInt(nats.DefaultMqttPort)},
		{Name: "client", Port: int32(nats.DefaultServerPort), TargetPort: intstr.FromInt(nats.DefaultServerPort)},
		{Name: "monitor", Port: int32(nats.DefaultHttpPort), TargetPort: intstr.FromInt(nats.DefaultHttpPort)},
	}
	// Client-facing: cluster, leaf, mqtt (LB/ingress and spec.services.nats apply here).
	clientPorts := []corev1.ServicePort{
		{Name: "cluster", Port: int32(nats.DefaultClusterPort), TargetPort: intstr.FromInt(nats.DefaultClusterPort)},
		{Name: "leaf", Port: int32(nats.DefaultLeafPort), TargetPort: intstr.FromInt(nats.DefaultLeafPort)},
		{Name: "mqtt", Port: int32(nats.DefaultMqttPort), TargetPort: intstr.FromInt(nats.DefaultMqttPort)},
	}
	// nats-server: client and monitor only. Empty type stays ClusterIP (non-TLS, in-cluster).
	serverPorts := []corev1.ServicePort{
		{Name: "client", Port: int32(nats.DefaultServerPort), TargetPort: intstr.FromInt(nats.DefaultServerPort)},
		{Name: "monitor", Port: int32(nats.DefaultHttpPort), TargetPort: intstr.FromInt(nats.DefaultHttpPort)},
	}
	serverType := cfg.serverServiceType
	if serverType == "" {
		serverType = string(corev1.ServiceTypeClusterIP)
	}

	storageQuantity := resource.MustParse(cfg.storageSize)
	if storageQuantity.IsZero() {
		storageQuantity = resource.MustParse(nats.DefaultStorageSizePVC)
	}
	pvcSpec := corev1.PersistentVolumeClaimSpec{
		AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
		Resources:   corev1.VolumeResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceStorage: storageQuantity}},
	}
	if cfg.storageClassName != "" {
		pvcSpec.StorageClassName = ptr.To(cfg.storageClassName)
	}

	return &microservice{
		name:                   "nats",
		isStatefulSet:          true,
		statefulSetServiceName: nats.HeadlessServiceName,
		volumeClaimTemplates:   []corev1.PersistentVolumeClaim{{ObjectMeta: metav1.ObjectMeta{Name: "js-data"}, Spec: pvcSpec}},
		imagePullSecret:        cfg.imagePullSecret,
		replicas:               cfg.replicas,
		labels:                 util.ComponentLabel("nats"),
		services: []service{
			{name: nats.HeadlessServiceName, serviceType: "ClusterIP", headless: true, ports: headlessPorts},
			{name: nats.ClientServiceName, serviceType: cfg.serviceType, serviceAnnotations: cfg.serviceAnnotations, trafficPolicy: getTrafficPolicy(cfg.serviceType, cfg.externalTrafficPolicy), ports: clientPorts},
			{name: nats.ServerServiceName, serviceType: serverType, serviceAnnotations: cfg.serverServiceAnnotations, trafficPolicy: getTrafficPolicy(serverType, cfg.serverExternalTrafficPolicy), headless: false, ports: serverPorts},
		},
		volumes: []corev1.Volume{
			{Name: "config", VolumeSource: corev1.VolumeSource{ConfigMap: &corev1.ConfigMapVolumeSource{LocalObjectReference: corev1.LocalObjectReference{Name: nats.ConfigMapName}}}},
			{Name: "jwt", VolumeSource: corev1.VolumeSource{ConfigMap: &corev1.ConfigMapVolumeSource{LocalObjectReference: corev1.LocalObjectReference{Name: nats.JWTBundleCMName}}}},
			{Name: "nats-site-server", VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{SecretName: nats.NatsSiteServerSecret}}},
			{Name: "nats-mqtt-server", VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{SecretName: nats.NatsMqttServerSecret}}},
			{Name: "jetstream-key", VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{SecretName: cfg.jetStreamKeySecret}}},
			{Name: "sys-user-creds", VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{SecretName: nats.HubSystemUserCredsSecret, Items: []corev1.KeyToPath{{Key: nats.HubSystemUserCredsDataKey, Path: "admin-hub.creds"}}}}},
		},
		securityContext: &corev1.PodSecurityContext{
			RunAsUser:  ptr.To[int64](10000), // UID
			RunAsGroup: ptr.To[int64](10000), // GID
			FSGroup:    ptr.To[int64](10000), // FSGroup
		},
		containers: []container{
			{
				name:            "nats",
				image:           cfg.image,
				imagePullPolicy: "Always",
				ports: []corev1.ContainerPort{
					{Name: "client", ContainerPort: nats.DefaultServerPort},
					{Name: "cluster", ContainerPort: nats.DefaultClusterPort},
					{Name: "leaf", ContainerPort: nats.DefaultLeafPort},
					{Name: "mqtt", ContainerPort: nats.DefaultMqttPort},
					{Name: "monitor", ContainerPort: nats.DefaultHttpPort},
				},
				env: []corev1.EnvVar{
					{Name: "NATS_CONF", Value: "/etc/nats/config/server.conf"},
					{Name: "NATS_SERVER_MODE", Value: "server"},
					{Name: "NATS_JWT_DIR", Value: "/home/runner/nats/jwt"},
					{Name: "NATS_JWT_MOUNT_DIR", Value: "/tmp/nats/jwt"},
					{Name: "NATS_CREDS_DIR", Value: "/etc/nats/creds"},
					{Name: "NATS_SYS_USER_CRED_PATH", Value: "/etc/nats/creds/admin-hub.creds"},
					{Name: "NATS_TLS_DIR", Value: "/etc/nats/certs"},
					{Name: "NATS_CERT_NAME", Value: "nats-site-server"},
					{Name: "NATS_MQTT_CERT_NAME", Value: "nats-mqtt-server"},
					{Name: "NATS_SERVER_PORT", Value: "4222"},
					{Name: "NATS_CLUSTER_PORT", Value: "6222"},
					{Name: "NATS_LEAF_PORT", Value: "7422"},
					{Name: "NATS_MQTT_PORT", Value: "8883"},
					{Name: "NATS_MONITOR_PORT", Value: "8222"},
					{Name: "NATS_JETSTREAM_STORE_DIR", Value: "/home/runner/data"},
					{Name: "NATS_HTTP_PORT", Value: "8222"},
					{Name: "JETSTREAM_KEY", ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: cfg.jetStreamKeySecret}, Key: "jsk"}}},
					{Name: "JETSTREAM_PREV_KEY", Value: ""},
					{Name: "SELFNAME", ValueFrom: &corev1.EnvVarSource{FieldRef: &corev1.ObjectFieldSelector{FieldPath: "metadata.name"}}},
					// Read by server.conf; a change rolls the StatefulSet (see nats.ResolverAllowDeleteEnv).
					{Name: nats.ResolverAllowDeleteEnv, Value: "true"},
				},
				volumeMounts: []corev1.VolumeMount{
					{Name: "config", MountPath: "/etc/nats/config"},
					{Name: "jwt", MountPath: "/tmp/nats/jwt"},
					{Name: "nats-site-server", MountPath: "/etc/nats/certs/nats-site-server"},
					{Name: "nats-mqtt-server", MountPath: "/etc/nats/certs/nats-mqtt-server"},
					{Name: "jetstream-key", MountPath: "/etc/nats/jetstream", ReadOnly: true},
					{Name: "sys-user-creds", MountPath: "/etc/nats/creds", ReadOnly: true},
					{Name: "js-data", MountPath: "/home/runner/data"},
				},
				readinessProbe: &corev1.Probe{
					ProbeHandler:        corev1.ProbeHandler{HTTPGet: &corev1.HTTPGetAction{Path: "/healthz?js-enabled-only=true", Port: intstr.FromInt32(nats.DefaultHttpPort)}},
					InitialDelaySeconds: 10,
					TimeoutSeconds:      5,
					PeriodSeconds:       10,
					SuccessThreshold:    1,
					FailureThreshold:    3,
				},
				livenessProbe: &corev1.Probe{
					ProbeHandler:        corev1.ProbeHandler{HTTPGet: &corev1.HTTPGetAction{Path: "/healthz?js-enabled-only=true", Port: intstr.FromInt32(nats.DefaultHttpPort)}},
					InitialDelaySeconds: 10,
					TimeoutSeconds:      5,
					PeriodSeconds:       30,
					FailureThreshold:    3,
					SuccessThreshold:    1,
				},
				// startupProbe: &corev1.Probe{
				// 	ProbeHandler:        corev1.ProbeHandler{HTTPGet: &corev1.HTTPGetAction{Path: "/healthz", Port: intstr.FromInt32(nats.DefaultHttpPort)}},
				// 	InitialDelaySeconds: 10,
				// 	TimeoutSeconds:      5,
				// 	PeriodSeconds:       10,
				// 	SuccessThreshold:    1,
				// 	FailureThreshold:    90,
				// },
			},
		},
		rbacRules: []rbacv1.PolicyRule{
			{Verbs: []string{"get", "list", "watch"}, APIGroups: []string{""}, Resources: []string{"configmaps", "secrets"}},
		},
	}
}

// newRouterMicroserviceWithName creates a router microservice with a custom name
func newRouterMicroserviceWithName(cfg routerMicroserviceConfig, name string) *microservice {
	cfg = filterRouterConfig(cfg)

	return &microservice{
		name: name,
		labels: mergeLabels(map[string]string{
			"application":          "interior-router",
			"skupper.io/component": "router",
			"skupper.io/type":      "site",
		}, util.ComponentLabel(routerName)),
		annotations: map[string]string{
			"prometheus.io/port":   "9090",
			"prometheus.io/scrape": "true",
		},
		services:        []service{}, // Secondary router doesn't create its own service
		imagePullSecret: cfg.imagePullSecret,
		replicas:        1,
		rbacRules: []rbacv1.PolicyRule{
			{
				Verbs:     []string{"get", "list", "watch"},
				APIGroups: []string{""},
				Resources: []string{"pods", "services", "endpoints"},
			},
			{
				Verbs:     []string{"get", "list", "watch"},
				APIGroups: []string{"apps"},
				Resources: []string{"deployments"},
			},
		},
		volumes: []corev1.Volume{
			{
				Name: "iofog-router-config",
				VolumeSource: corev1.VolumeSource{
					ConfigMap: &corev1.ConfigMapVolumeSource{
						LocalObjectReference: corev1.LocalObjectReference{Name: "iofog-router"},
						Items: []corev1.KeyToPath{
							{Key: "skrouterd.json", Path: "skrouterd.json"},
						},
					},
				},
			},
			{
				Name: "router-site-server",
				VolumeSource: corev1.VolumeSource{
					Secret: &corev1.SecretVolumeSource{
						SecretName: "router-site-server",
					},
				},
			},
			{
				Name: "router-local-server",
				VolumeSource: corev1.VolumeSource{
					Secret: &corev1.SecretVolumeSource{
						SecretName: "router-local-server",
					},
				},
			},
		},
		containers: []container{
			{
				name:            routerName,
				image:           cfg.image,
				imagePullPolicy: "Always",
				command: []string{
					"/home/skrouterd/bin/launch.sh",
				},
				ports: []corev1.ContainerPort{
					{
						Name:          "amqps",
						ContainerPort: 5671,
						Protocol:      corev1.ProtocolTCP,
					},
					{
						Name:          "http",
						ContainerPort: 9090,
						Protocol:      corev1.ProtocolTCP,
					},
					{
						Name:          "inter-router",
						ContainerPort: 55671,
						Protocol:      corev1.ProtocolTCP,
					},
					{
						Name:          "edge",
						ContainerPort: 45671,
						Protocol:      corev1.ProtocolTCP,
					},
				},
				readinessProbe: &corev1.Probe{
					ProbeHandler: corev1.ProbeHandler{
						HTTPGet: &corev1.HTTPGetAction{
							Port:   intstr.FromInt(9090),
							Path:   "/healthz",
							Scheme: corev1.URISchemeHTTP,
						},
					},
					InitialDelaySeconds: 1,
					TimeoutSeconds:      1,
					PeriodSeconds:       10,
					FailureThreshold:    3,
					SuccessThreshold:    1,
				},
				livenessProbe: &corev1.Probe{
					ProbeHandler: corev1.ProbeHandler{
						HTTPGet: &corev1.HTTPGetAction{
							Port:   intstr.FromInt(9090),
							Path:   "/healthz",
							Scheme: corev1.URISchemeHTTP,
						},
					},
					InitialDelaySeconds: 60,
					TimeoutSeconds:      1,
					PeriodSeconds:       10,
					FailureThreshold:    3,
					SuccessThreshold:    1,
				},
				env: []corev1.EnvVar{
					{
						Name:  "APPLICATION_NAME",
						Value: routerName,
					},
					{
						Name:  "QDROUTERD_AUTO_MESH_DISCOVERY",
						Value: "QUERY",
					},
					{
						Name:  "QDROUTERD_CONF",
						Value: "/tmp/skrouterd.json",
					},
					{
						Name:  "QDROUTERD_CONF_TYPE",
						Value: "json",
					},
					{
						Name:  "SSL_PROFILE_PATH",
						Value: "/etc/skupper-router-certs",
					},
					{
						Name:  "SKUPPER_SITE_ID",
						Value: "default-router",
					},
					{
						Name:  "SKUPPER_SITE_NAME",
						Value: "default-router",
					},
					{
						Name:  "SKUPPER_PLATFORM",
						Value: "kubernetes",
					},
				},
				volumeMounts: []corev1.VolumeMount{
					{
						Name:      "iofog-router-config",
						MountPath: "/tmp",
					},
					{
						Name:      "router-site-server",
						MountPath: "/etc/skupper-router-certs/router-site-server",
					},
					{
						Name:      "router-local-server",
						MountPath: "/etc/skupper-router-certs/router-local-server",
					},
				},
			},
		},
	}
}

func getSSLValue(ssl *bool) string {
	if ssl == nil {
		return "false"
	}
	return strconv.FormatBool(*ssl)
}

func getCAValue(ca *string) string {
	if ca == nil {
		return ""
	}
	return *ca
}

// getTrafficPolicy returns the externalTrafficPolicy for a service. Only LoadBalancer and NodePort
// may have this field set; for ClusterIP it must be empty. When override is "Local" or "Cluster" it
// is used; when omitted, LoadBalancer defaults to Local and NodePort to Cluster.
func getTrafficPolicy(serviceType string, override string) string {
	if strings.EqualFold(serviceType, string(corev1.ServiceTypeClusterIP)) {
		return ""
	}
	if strings.EqualFold(override, string(corev1.ServiceExternalTrafficPolicyTypeLocal)) {
		return string(corev1.ServiceExternalTrafficPolicyTypeLocal)
	}
	if strings.EqualFold(override, string(corev1.ServiceExternalTrafficPolicyTypeCluster)) {
		return string(corev1.ServiceExternalTrafficPolicyTypeCluster)
	}
	if strings.EqualFold(serviceType, string(corev1.ServiceTypeLoadBalancer)) {
		return string(corev1.ServiceExternalTrafficPolicyTypeLocal)
	}
	if strings.EqualFold(serviceType, string(corev1.ServiceTypeNodePort)) {
		return string(corev1.ServiceExternalTrafficPolicyTypeCluster)
	}
	return ""
}
