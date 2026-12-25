package controllers

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	iofogclient "github.com/eclipse-iofog/iofog-go-sdk/v3/pkg/client"
	op "github.com/eclipse-iofog/iofog-go-sdk/v3/pkg/k8s/operator"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	natsPodPrefix = "nats-"
	// natsPVCPrefix is <volume claim template>-<pod name prefix>, as the StatefulSet names its PVCs.
	natsPVCPrefix = "js-data-" + natsPodPrefix

	natsScaleStepDelay = 2 * time.Second
	natsPodGoneDelay   = 5 * time.Second
	natsPeerRetryDelay = 10 * time.Second

	// natsPeerRemoveTimeoutSeconds is longer than for other calls: the Controller tries every hub
	// address in turn and waits for JetStream before it answers.
	natsPeerRemoveTimeoutSeconds = 60
)

// natsHubPeerRemover is the part of the Controller client that removes JetStream peers.
type natsHubPeerRemover interface {
	RemoveNatsHubPeers(req *iofogclient.NatsHubPeersRemoveRequest) (iofogclient.NatsHubPeersRemoveResponse, error)
}

// controllerPeerRemover sends the peer removal with a longer timeout, in the session of a logged-in client.
type controllerPeerRemover struct {
	session   *iofogclient.Client
	tlsConfig *tls.Config
}

func (c controllerPeerRemover) RemoveNatsHubPeers(req *iofogclient.NatsHubPeersRemoveRequest) (iofogclient.NatsHubPeersRemoveResponse, error) {
	baseURL, err := url.Parse(c.session.GetBaseURL())
	if err != nil {
		return iofogclient.NatsHubPeersRemoveResponse{}, err
	}
	clt := iofogclient.New(iofogclient.Options{
		BaseURL:   baseURL,
		Timeout:   natsPeerRemoveTimeoutSeconds,
		TLSConfig: c.tlsConfig,
	})
	clt.SetAccessToken(c.session.GetAccessToken())
	return clt.RemoveNatsHubPeers(req)
}

// nextNatsReplicas returns the replica count for this pass. Scaling down goes one pod at a time:
// JetStream counts a stopped server as a peer until it is removed, so stopping several pods at once
// could leave less than a majority and no leader to remove them. The PVC of a stopped pod marks a
// step that isn't finished.
func (r *ControlPlaneReconciler) nextNatsReplicas(ctx context.Context, desired int32) (int32, error) {
	st := &appsv1.StatefulSet{}
	err := r.Client.Get(ctx, types.NamespacedName{Name: "nats", Namespace: r.cp.Namespace}, st)
	if k8serrors.IsNotFound(err) {
		return desired, nil
	}
	if err != nil {
		return 0, err
	}
	current := int32(1)
	if st.Spec.Replicas != nil {
		current = *st.Spec.Replicas
	}
	if current <= desired {
		return desired, nil
	}
	leftover, err := r.natsPVCsFrom(ctx, current)
	if err != nil {
		return 0, err
	}
	if len(leftover) > 0 {
		return current, nil
	}
	return current - 1, nil
}

// finishNatsScaleDown removes the hub pods from replicas upwards from the JetStream cluster and then
// deletes their PVCs. It requeues until that is done and the hub has the desired size.
func (r *ControlPlaneReconciler) finishNatsScaleDown(ctx context.Context, remover natsHubPeerRemover, replicas, desired int32) op.Reconciliation {
	pvcs, err := r.natsPVCsFrom(ctx, replicas)
	if err != nil {
		return op.ReconcileWithError(err)
	}
	if len(pvcs) > 0 {
		servers := make([]string, 0, len(pvcs))
		for ordinal := range pvcs {
			servers = append(servers, natsPodPrefix+strconv.Itoa(int(ordinal)))
		}
		slices.Sort(servers)

		for _, name := range servers {
			err := r.Client.Get(ctx, types.NamespacedName{Name: name, Namespace: r.cp.Namespace}, &corev1.Pod{})
			if err == nil {
				r.log.Info("Waiting for NATS pod to stop", "Pod.Name", name)
				return op.ReconcileWithRequeue(natsPodGoneDelay)
			}
			if !k8serrors.IsNotFound(err) {
				return op.ReconcileWithError(err)
			}
		}

		if _, err := remover.RemoveNatsHubPeers(&iofogclient.NatsHubPeersRemoveRequest{Servers: servers}); err != nil {
			var httpErr *iofogclient.HTTPError
			if errors.As(err, &httpErr) && (httpErr.Code == http.StatusBadRequest || httpErr.Code == http.StatusForbidden) {
				return op.ReconcileWithError(fmt.Errorf("remove JetStream peers %v: %w", servers, err))
			}
			// Usually short: NATS hasn't marked the server offline yet, there is no JetStream leader
			// at the moment, or the Controller is being updated. A repeated call is safe. A hub that
			// already lost its majority doesn't recover by waiting; the log carries the reason.
			r.log.Info("Could not remove JetStream peers yet; retrying", "servers", servers, "reason", err.Error())
			return op.ReconcileWithRequeue(natsPeerRetryDelay)
		}

		for _, pvc := range pvcs {
			r.log.Info("Deleting PersistentVolumeClaim of removed NATS pod", "PersistentVolumeClaim.Name", pvc.Name)
			if err := r.Client.Delete(ctx, pvc); client.IgnoreNotFound(err) != nil {
				return op.ReconcileWithError(err)
			}
		}
	}
	if replicas > desired {
		return op.ReconcileWithRequeue(natsScaleStepDelay)
	}
	return op.Continue()
}

// natsPVCsFrom returns the JetStream PVCs of hub pods with an ordinal of first or higher, by
// ordinal. PVCs that are already being deleted are left out.
func (r *ControlPlaneReconciler) natsPVCsFrom(ctx context.Context, first int32) (map[int32]*corev1.PersistentVolumeClaim, error) {
	list := &corev1.PersistentVolumeClaimList{}
	if err := r.Client.List(ctx, list, client.InNamespace(r.cp.Namespace)); err != nil {
		return nil, err
	}
	found := map[int32]*corev1.PersistentVolumeClaim{}
	for i := range list.Items {
		pvc := &list.Items[i]
		suffix, ok := strings.CutPrefix(pvc.Name, natsPVCPrefix)
		if !ok || pvc.DeletionTimestamp != nil {
			continue
		}
		ordinal, err := strconv.ParseInt(suffix, 10, 32)
		if err != nil || strconv.FormatInt(ordinal, 10) != suffix || ordinal < int64(first) {
			continue
		}
		found[int32(ordinal)] = pvc
	}
	return found, nil
}
