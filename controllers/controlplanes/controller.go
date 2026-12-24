package controllers

import (
	"context"

	iofogclient "github.com/eclipse-iofog/iofog-go-sdk/v3/pkg/client"
	op "github.com/eclipse-iofog/iofog-go-sdk/v3/pkg/k8s/operator"
	cpv3 "github.com/eclipse-iofog/iofog-operator/v3/apis/controlplanes/v3"
	"github.com/eclipse-iofog/iofog-operator/v3/controllers/controlplanes/nats"
	"github.com/eclipse-iofog/iofog-operator/v3/internal/auth/consoleclient"
	"github.com/go-logr/logr"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
)

// ControlPlaneReconciler reconciles a ControlPlane object.
type ControlPlaneReconciler struct {
	client.Client
	Log                  logr.Logger
	log                  logr.Logger
	Scheme               *runtime.Scheme
	cp                   cpv3.ControlPlane
	ConsoleClientUpdater consoleclient.Updater

	// BuildID identifies this operator build. A ready ControlPlane that another build brought up to
	// date gets one full pass. Empty turns that off.
	BuildID string

	// controllerURL replaces the in-cluster Controller API address in tests.
	controllerURL string
}

// +kubebuilder:rbac:groups=datasance.com,resources=controlplanes,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=datasance.com,resources=controlplanes/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=datasance.com,resources=controlplanes/finalizers,verbs=get;update;patch
// +kubebuilder:rbac:groups=apps,resources=statefulsets,verbs=get;list;watch;create;update;patch;delete

func (r *ControlPlaneReconciler) Reconcile(ctx context.Context, request ctrl.Request) (ctrl.Result, error) {
	r.log = r.Log.WithValues("controlplane", request.NamespacedName)

	// Fetch the ControlPlane control plane
	if err := r.Client.Get(ctx, request.NamespacedName, &r.cp); err != nil {
		if k8serrors.IsNotFound(err) {
			// Request object not found, could have been deleted after reconcile request.
			// Owned objects are automatically garbage collected. For additional cleanup logic use finalizers.
			// Return and don't requeue
			return op.DoNotRequeue()
		}
		// Error reading the object - requeue the request.
		return op.RequeueWithError(err)
	}

	holder, err := r.namespaceHolder(ctx)
	if err != nil {
		return op.RequeueWithError(err)
	}
	if holder != r.cp.Name {
		recon := r.refuse(ctx, holder)
		return recon.Result()
	}

	// Reconcile based on state
	reconciler, err := r.getReconcileFunc(ctx)
	if err != nil {
		return op.RequeueWithError(err)
	}

	recon := reconciler(ctx)

	return recon.Result()
}

// natsLoadBalancerPredicate passes events of the nats Service that can bring a new LoadBalancer
// address: the first sight of the Service and a change of its LoadBalancer status.
func natsLoadBalancerPredicate() predicate.Predicate {
	return predicate.Funcs{
		CreateFunc: func(e event.CreateEvent) bool {
			return e.Object.GetName() == nats.ClientServiceName
		},
		UpdateFunc: func(e event.UpdateEvent) bool {
			before, okBefore := e.ObjectOld.(*corev1.Service)
			after, okAfter := e.ObjectNew.(*corev1.Service)
			return okBefore && okAfter && after.Name == nats.ClientServiceName &&
				!equality.Semantic.DeepEqual(before.Status.LoadBalancer, after.Status.LoadBalancer)
		},
		DeleteFunc:  func(event.DeleteEvent) bool { return false },
		GenericFunc: func(event.GenericEvent) bool { return false },
	}
}

func (r *ControlPlaneReconciler) SetupWithManager(mgr ctrl.Manager) error {
	iofogclient.SetGlobalRetries(iofogclient.Retries{
		Timeout: 0,
		CustomMessage: map[string]int{
			"timeout": 0,
			"refuse":  0,
		},
	})

	return ctrl.NewControllerManagedBy(mgr).
		For(&cpv3.ControlPlane{}).
		Owns(&corev1.Service{}, builder.WithPredicates(natsLoadBalancerPredicate())).
		Complete(r)
}
