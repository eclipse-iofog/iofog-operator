package controllers

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/go-logr/logr"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	cpv3 "github.com/eclipse-iofog/iofog-operator/v3/apis/controlplanes/v3"
	"github.com/eclipse-iofog/iofog-operator/v3/controllers/controlplanes/nats"
	"github.com/eclipse-iofog/iofog-operator/v3/internal/util"
)

var upgradeRequest = ctrl.Request{NamespacedName: types.NamespacedName{Namespace: "cp-ns", Name: "test-cp"}}

// upgradeEnv is a cluster with one ControlPlane and a Controller API that accepts every call.
type upgradeEnv struct {
	client        client.Client
	scheme        *runtime.Scheme
	controllerURL string
	writes        atomic.Int32
}

func newUpgradeEnv(t *testing.T) *upgradeEnv {
	t.Helper()
	return newUpgradeEnvWithAnswer(t, `{"accessToken":"token"}`)
}

// newUpgradeEnvWithAnswer sets the answer of the Controller to every call.
func newUpgradeEnvWithAnswer(t *testing.T, answer string) *upgradeEnv {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(answer))
	}))
	t.Cleanup(srv.Close)

	scheme := runtime.NewScheme()
	utilruntime.Must(clientgoscheme.AddToScheme(scheme))
	utilruntime.Must(cpv3.AddToScheme(scheme))

	cp := &cpv3.ControlPlane{
		ObjectMeta: metav1.ObjectMeta{Namespace: "cp-ns", Name: "test-cp", UID: "cp", Generation: 1},
		Spec: cpv3.ControlPlaneSpec{
			Auth: cpv3.Auth{Mode: cpv3.AuthModeEmbedded, Bootstrap: &cpv3.AuthBootstrap{Username: "admin", Password: "ReplaceMe1!"}},
			Services: cpv3.Services{
				Controller: cpv3.Service{Type: "NodePort"},
				Router:     cpv3.Service{Type: "NodePort"},
				Nats:       cpv3.Service{Type: "NodePort"},
			},
		},
	}
	cp.Spec.Controller.PublicUrl = "http://controller.example.com"
	cp.Spec.Ingresses.Router.Address = "router.example.com"
	cp.Spec.Ingresses.Nats.Address = "nats.example.com"

	env := &upgradeEnv{scheme: scheme, controllerURL: srv.URL + "/api/v3"}
	env.client = fake.NewClientBuilder().WithScheme(scheme).WithObjects(cp).WithStatusSubresource(cp).
		WithInterceptorFuncs(interceptor.Funcs{
			Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
				env.writes.Add(1)
				return c.Create(ctx, obj, opts...)
			},
			Update: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
				env.writes.Add(1)
				return c.Update(ctx, obj, opts...)
			},
			SubResourceUpdate: func(ctx context.Context, c client.Client, name string, obj client.Object, opts ...client.SubResourceUpdateOption) error {
				env.writes.Add(1)
				return c.SubResource(name).Update(ctx, obj, opts...)
			},
		}).Build()
	return env
}

// reconcile runs an operator of the given build until it has nothing left to do.
func (e *upgradeEnv) reconcile(t *testing.T, build string) {
	t.Helper()
	r := &ControlPlaneReconciler{Client: e.client, Log: logr.Discard(), Scheme: e.scheme, BuildID: build, controllerURL: e.controllerURL}
	for range 5 {
		result, err := r.Reconcile(context.Background(), upgradeRequest)
		require.NoError(t, err)
		if result.IsZero() {
			require.True(t, e.controlPlane(t).IsReady())
			return
		}
	}
	require.Fail(t, "the ControlPlane doesn't get ready")
}

func (e *upgradeEnv) controlPlane(t *testing.T) *cpv3.ControlPlane {
	t.Helper()
	cp := &cpv3.ControlPlane{}
	require.NoError(t, e.client.Get(context.Background(), upgradeRequest.NamespacedName, cp))
	return cp
}

func (e *upgradeEnv) hub(t *testing.T) (*corev1.ConfigMap, *appsv1.StatefulSet) {
	t.Helper()
	cm, st := &corev1.ConfigMap{}, &appsv1.StatefulSet{}
	require.NoError(t, e.client.Get(context.Background(), types.NamespacedName{Namespace: "cp-ns", Name: nats.ConfigMapName}, cm))
	require.NoError(t, e.client.Get(context.Background(), types.NamespacedName{Namespace: "cp-ns", Name: "nats"}, st))
	return cm, st
}

// podTemplates returns the pod template of every workload. A change of one restarts its pods.
func (e *upgradeEnv) podTemplates(t *testing.T) map[string]corev1.PodTemplateSpec {
	t.Helper()
	templates := map[string]corev1.PodTemplateSpec{}
	deployments := &appsv1.DeploymentList{}
	require.NoError(t, e.client.List(context.Background(), deployments))
	for i := range deployments.Items {
		templates[deployments.Items[i].Name] = deployments.Items[i].Spec.Template
	}
	_, st := e.hub(t)
	templates[st.Name] = st.Spec.Template
	return templates
}

// makeOlder puts the hub back to the settings of an operator without the allow_delete variable.
func (e *upgradeEnv) makeOlder(t *testing.T) {
	t.Helper()
	cm, st := e.hub(t)
	cm.Data[nats.ServerConfKey()] = "# written by an older operator\n"
	require.NoError(t, e.client.Update(context.Background(), cm))
	c := &st.Spec.Template.Spec.Containers[0]
	c.Env = slices.DeleteFunc(c.Env, func(v corev1.EnvVar) bool { return v.Name == nats.ResolverAllowDeleteEnv })
	require.NoError(t, e.client.Update(context.Background(), st))
}

func (e *upgradeEnv) requireCurrentHub(t *testing.T) {
	t.Helper()
	cm, st := e.hub(t)
	require.Contains(t, cm.Data[nats.ServerConfKey()], "allow_delete: $"+nats.ResolverAllowDeleteEnv)
	v, _ := envValue(st.Spec.Template.Spec.Containers[0].Env, nats.ResolverAllowDeleteEnv)
	require.Equal(t, "true", v)
	v, _ = envValue(st.Spec.Template.Spec.Containers[0].Env, nats.ClusterAdvertiseEnv)
	require.Equal(t, nats.PodClusterAdvertise("$(SELFNAME)", "cp-ns"), v)
}

// A ready ControlPlane from an operator that didn't record its build is brought up to date by the
// new operator without a change of the spec.
func TestOperatorUpgrade_UpdatesReadyControlPlane(t *testing.T) {
	e := newUpgradeEnv(t)
	e.reconcile(t, "")
	require.NotContains(t, e.controlPlane(t).Annotations, util.ReconciledByAnnotation())
	e.makeOlder(t)

	e.reconcile(t, "new")
	e.requireCurrentHub(t)
	require.Equal(t, "1/new", e.controlPlane(t).Annotations[util.ReconciledByAnnotation()])
}

// The old operator can still take a spec change after the new one has run. The new operator then
// handles the same change again.
func TestOperatorUpgrade_OldOperatorTookTheChange(t *testing.T) {
	e := newUpgradeEnv(t)
	e.reconcile(t, "new")

	cp := e.controlPlane(t)
	cp.Generation = 2
	require.NoError(t, e.client.Update(context.Background(), cp))
	e.reconcile(t, "")
	e.makeOlder(t)

	e.reconcile(t, "new")
	e.requireCurrentHub(t)
	require.Equal(t, "2/new", e.controlPlane(t).Annotations[util.ReconciledByAnnotation()])
}

func TestOperatorUpgrade_UnchangedControlPlane(t *testing.T) {
	e := newUpgradeEnv(t)
	e.reconcile(t, "new")

	// kubectl rollout restart leaves an annotation. Without it the pods would restart once more.
	controller := &appsv1.Deployment{}
	require.NoError(t, e.client.Get(context.Background(), types.NamespacedName{Namespace: "cp-ns", Name: "controller"}, controller))
	controller.Spec.Template.Annotations = map[string]string{"kubectl.kubernetes.io/restartedAt": "2026-01-01T00:00:00Z"}
	require.NoError(t, e.client.Update(context.Background(), controller))
	templates := e.podTemplates(t)
	require.Len(t, templates, 3)

	// The same build, for example after a restart of the operator, writes nothing.
	e.writes.Store(0)
	e.reconcile(t, "new")
	require.Zero(t, e.writes.Load())

	// Another build with the same settings does one pass and restarts no pods.
	e.reconcile(t, "newer")
	require.NotZero(t, e.writes.Load())
	require.Equal(t, templates, e.podTemplates(t))
	e.writes.Store(0)
	e.reconcile(t, "newer")
	require.Zero(t, e.writes.Load())
}
