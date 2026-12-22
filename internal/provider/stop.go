package provider

import (
	"fmt"

	cnpgv1 "github.com/cloudnative-pg/cloudnative-pg/api/v1"
	"github.com/cloudnative-pg/cloudnative-pg/pkg/reconciler/hibernation"
	"github.com/cloudnative-pg/cloudnative-pg/pkg/utils"
	"github.com/openeverest/openeverest/v2/provider-runtime/controller"
	appsv1 "k8s.io/api/apps/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/openeverest/provider-cloudnative-pg/internal/common"
)

// applyStop stops the cluster with CloudNativePG's declarative
// hibernation: the operator stops every instance and keeps their PVCs.
//
// The annotation is rendered only while a stop is requested. On start the
// provider stops applying it, so server-side apply removes it and the
// operator starts the instances again. Not rendering "off" leaves a
// hibernation someone else set on the Cluster alone.
func applyStop(c *controller.Context, pg *cnpgv1.Cluster) {
	if !c.Instance().StopRequested() {
		return
	}
	if pg.Annotations == nil {
		pg.Annotations = map[string]string{}
	}
	pg.Annotations[utils.HibernationAnnotationName] = string(utils.HibernationAnnotationValueOn)
}

// stopStatus reports a cluster asked to stop: Stopped once the operator has
// stopped every instance and the PgBouncer pods are gone, Stopping with the
// operator's progress until then.
func stopStatus(c *controller.Context, pg *cnpgv1.Cluster) (controller.Status, error) {
	cond := meta.FindStatusCondition(pg.Status.Conditions, hibernation.HibernationConditionType)
	switch {
	case pg.Annotations[utils.HibernationAnnotationName] != string(utils.HibernationAnnotationValueOn) || cond == nil:
		return controller.Stopping("waiting for CloudNativePG to start hibernating the cluster"), nil
	case cond.Status != metav1.ConditionTrue:
		message := cond.Message
		if message == "" {
			message = cond.Reason
		}
		return controller.Stopping("CloudNativePG: " + message), nil
	}

	if proxy, ok := c.Instance().Spec.Components[common.ComponentProxy]; ok {
		names := []string{poolerName(c.Name())}
		params, err := proxyParameters(proxy)
		if err != nil {
			return controller.Status{}, fmt.Errorf("failed to decode the PgBouncer parameters: %w", err)
		}
		if params.ReadOnly {
			names = append(names, poolerROName(c.Name()))
		}
		var remaining int32
		for _, name := range names {
			deployment := &appsv1.Deployment{}
			err := c.Get(deployment, name)
			if err != nil && !apierrors.IsNotFound(err) {
				return controller.Status{}, fmt.Errorf("failed to get the PgBouncer deployment %q: %w", name, err)
			}
			remaining += deployment.Status.Replicas
		}
		if remaining > 0 {
			return controller.Stopping(fmt.Sprintf("waiting for PgBouncer pods to stop (%d left)", remaining)), nil
		}
	}
	return controller.Stopped(), nil
}
