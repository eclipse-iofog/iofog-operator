package controllers

import (
	"context"
	"fmt"

	op "github.com/eclipse-iofog/iofog-go-sdk/v3/pkg/k8s/operator"

	"github.com/eclipse-iofog/iofog-operator/v3/internal/util"
)

type reconcileFunc = func(ctx context.Context) op.Reconciliation

func (r *ControlPlaneReconciler) getReconcileFunc(ctx context.Context) (reconcileFunc, error) {
	if r.cp.IsReady() {
		return r.reconcileReady, nil
	}

	if r.cp.IsDeploying() {
		return r.reconcileDeploying, nil
	}

	if r.cp.IsUpdating() {
		return r.reconcileUpdating, nil
	}
	// If invalid state, migrate state to deploying to restart on sane basis
	r.cp.SetConditionDeploying(nil)

	if err := r.Status().Update(ctx, &r.cp); err != nil {
		return nil, err
	}

	return r.reconcileDeploying, nil
}

func (r *ControlPlaneReconciler) reconcileReady(ctx context.Context) op.Reconciliation {
	r.log.Info(fmt.Sprintf("reconcileReady() ControlPlane %s", r.cp.Name))

	if r.reconciledByOtherBuild() {
		// Another operator version can generate other settings, and nothing else would apply them
		// before the next change of the spec.
		r.log.Info(fmt.Sprintf("ControlPlane %s was last updated by another operator build; updating", r.cp.Name))
	} else {
		changed, err := r.natsLoadBalancerAddressChanged(ctx)
		if err != nil {
			return op.ReconcileWithError(err)
		}
		if !changed {
			return op.Reconcile()
		}

		// A full pass reissues the certificates, updates server.conf and registers the new address.
		r.log.Info(fmt.Sprintf("NATS LoadBalancer address changed for ControlPlane %s; updating", r.cp.Name))
	}
	r.cp.SetConditionUpdating(nil)
	if err := r.Status().Update(ctx, &r.cp); err != nil {
		return op.ReconcileWithError(err)
	}

	return r.reconcileUpdating(ctx)
}

// reconciledBy names the spec generation and the operator build of a finished pass. An older operator
// can take a spec change while it is being replaced. It leaves the annotation as it is, and the
// generation then shows that this build has not handled that change.
func (r *ControlPlaneReconciler) reconciledBy() string {
	return fmt.Sprintf("%d/%s", r.cp.Generation, r.BuildID)
}

func (r *ControlPlaneReconciler) reconciledByOtherBuild() bool {
	return r.BuildID != "" && r.cp.Annotations[util.ReconciledByAnnotation()] != r.reconciledBy()
}

func (r *ControlPlaneReconciler) setReconciledBy() {
	if r.BuildID == "" {
		return
	}
	if r.cp.Annotations == nil {
		r.cp.Annotations = map[string]string{}
	}
	r.cp.Annotations[util.ReconciledByAnnotation()] = r.reconciledBy()
}

func (r *ControlPlaneReconciler) reconcileDeploying(ctx context.Context) op.Reconciliation {
	r.log.Info(fmt.Sprintf("reconcileDeploying() ControlPlane %s", r.cp.Name))

	// Error chan for reconcile routines
	reconcilerCount := 3
	reconChan := make(chan op.Reconciliation, reconcilerCount)

	// Reconcile Router
	go reconcileRoutine(ctx, r.reconcileRouter, reconChan)

	// Reconcile NATS (when enabled)
	go reconcileRoutine(ctx, r.reconcileNats, reconChan)

	// Reconcile Iofog Controller
	go reconcileRoutine(ctx, r.reconcileIofogController, reconChan)

	// Wait for all parallel recons and evaluate results
	finRecon := op.Reconciliation{}

	for i := 0; i < reconcilerCount; i++ {
		recon := <-reconChan
		if recon.Err != nil {
			if finRecon.Err == nil {
				// Create new err
				finRecon.Err = recon.Err
			} else {
				// Append
				finRecon.Err = fmt.Errorf("%s\n%s", finRecon.Err.Error(), recon.Err.Error()) //nolint:errorlint
			}
		}
		// End overrides all
		if recon.End {
			finRecon.End = true
		}
		// Record largest requeue
		if recon.Requeue {
			finRecon.Requeue = true
			if recon.Delay > finRecon.Delay {
				finRecon.Delay = recon.Delay
			}
		}
	}

	if finRecon.IsFinal() {
		r.log.Info(fmt.Sprintf("reconcileDeploying() ControlPlane %s isFinal", r.cp.Name))

		return finRecon
	}

	// deploying -> ready
	if r.cp.IsDeploying() {
		r.log.Info(fmt.Sprintf("reconcileDeploying() ControlPlane %s setReady", r.cp.Name))
		r.cp.SetConditionReady(&r.log) // temporary logger
		r.log.Info(fmt.Sprintf("reconcileDeploying() ControlPlane %s -- write status update, new conditions %v", r.cp.Name, r.cp.Status.Conditions))

		if err := r.Status().Update(ctx, &r.cp); err != nil {
			r.log.Error(err, fmt.Sprintf("reconcileDeploying() ControlPlane %s -- failed to update status", r.cp.Name))

			return op.ReconcileWithError(err)
		}

		r.setReconciledBy()
		if err := r.Update(ctx, &r.cp); err != nil {
			return op.ReconcileWithError(err)
		}

		r.log.Info(fmt.Sprintf("Control Plane %s is ready", r.cp.Name))

		return op.Reconcile()
	}

	return op.Continue()
}

func (r *ControlPlaneReconciler) reconcileUpdating(ctx context.Context) op.Reconciliation {
	r.log.Info(fmt.Sprintf("reconcileUpdating() ControlPlane %s", r.cp.Name))

	// Error chan for reconcile routines
	reconcilerCount := 3
	reconChan := make(chan op.Reconciliation, reconcilerCount)

	// Reconcile Router
	go reconcileRoutine(ctx, r.reconcileRouter, reconChan)

	// Reconcile NATS (when enabled)
	go reconcileRoutine(ctx, r.reconcileNats, reconChan)

	// Reconcile Iofog Controller
	go reconcileRoutine(ctx, r.reconcileIofogController, reconChan)

	// Wait for all parallel recons and evaluate results
	finRecon := op.Reconciliation{}

	for i := 0; i < reconcilerCount; i++ {
		recon := <-reconChan
		if recon.Err != nil {
			if finRecon.Err == nil {
				// Create new err
				finRecon.Err = recon.Err
			} else {
				// Append
				finRecon.Err = fmt.Errorf("%s\n%s", finRecon.Err.Error(), recon.Err.Error()) //nolint:errorlint
			}
		}
		// End overrides all
		if recon.End {
			finRecon.End = true
		}
		// Record largest requeue
		if recon.Requeue {
			finRecon.Requeue = true
			if recon.Delay > finRecon.Delay {
				finRecon.Delay = recon.Delay
			}
		}
	}

	if finRecon.IsFinal() {
		r.log.Info(fmt.Sprintf("reconcileUpdating() ControlPlane %s isFinal", r.cp.Name))

		return finRecon
	}

	// updating -> ready
	if r.cp.IsUpdating() {
		r.log.Info(fmt.Sprintf("reconcileUpdating() ControlPlane %s setReady", r.cp.Name))
		r.cp.SetConditionReady(&r.log) // temporary logger
		r.log.Info(fmt.Sprintf("reconcileUpdating() ControlPlane %s -- write status update, new conditions %v", r.cp.Name, r.cp.Status.Conditions))

		if err := r.Status().Update(ctx, &r.cp); err != nil {
			r.log.Error(err, fmt.Sprintf("reconcileUpdating() ControlPlane %s -- failed to update status", r.cp.Name))

			return op.ReconcileWithError(err)
		}

		r.setReconciledBy()
		if err := r.Update(ctx, &r.cp); err != nil {
			return op.ReconcileWithError(err)
		}

		r.log.Info(fmt.Sprintf("Control Plane %s is ready", r.cp.Name))

		return op.Reconcile()
	}

	return op.Continue()
}
