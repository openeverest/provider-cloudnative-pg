package provider

import (
	"fmt"
	"os"
	"strings"

	goversion "github.com/hashicorp/go-version"
	appsv1 "k8s.io/api/apps/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"

	corev1alpha1 "github.com/openeverest/openeverest/v2/api/core/v1alpha1"
	"github.com/openeverest/openeverest/v2/provider-runtime/controller"
)

const (
	targetOperatorVersionEnv  = "TARGET_OPERATOR_VERSION"
	operatorDeploymentNameEnv = "OPERATOR_DEPLOYMENT_NAME"
	providerNamespaceEnv      = "PROVIDER_NAMESPACE"
	defaultOperatorDeployment = "cnpg-operator"

	reasonOperatorUpgradeUnsupported = "OperatorUpgradeUnsupported"
	reasonOperatorUpgradeUnverified  = "OperatorUpgradeUnverified"
)

var _ controller.UpgradeProvider = (*Provider)(nil)

// CheckUpgrade prevents provider upgrades that would roll CloudNativePG back
// or skip an operator minor. CNPG supports sequential minor upgrades; both
// directions use the live Deployment image, not a Provider annotation, so an
// externally changed operator is detected as well.
func (p *Provider) CheckUpgrade(h *controller.HookContext, _ *corev1alpha1.ProviderSpec, _ []corev1alpha1.Instance) []controller.UpgradeIssue {
	targetRaw := strings.TrimSpace(os.Getenv(targetOperatorVersionEnv))
	if targetRaw == "" {
		return []controller.UpgradeIssue{unverifiedOperatorIssue(
			"cannot verify operator compatibility: " + targetOperatorVersionEnv + " is not set on the preflight job",
		)}
	}
	target, err := goversion.NewVersion(targetRaw)
	if err != nil {
		return []controller.UpgradeIssue{unverifiedOperatorIssue(
			fmt.Sprintf("cannot verify operator compatibility: target version %q is invalid", targetRaw),
		)}
	}

	name := strings.TrimSpace(os.Getenv(operatorDeploymentNameEnv))
	if name == "" {
		name = defaultOperatorDeployment
	}
	namespace := strings.TrimSpace(os.Getenv(providerNamespaceEnv))
	if namespace == "" {
		return []controller.UpgradeIssue{unverifiedOperatorIssue(
			"cannot verify operator compatibility: " + providerNamespaceEnv + " is not set on the preflight job",
		)}
	}
	deployment := &appsv1.Deployment{}
	err = h.Client().Get(h.Context(), client.ObjectKey{Name: name, Namespace: namespace}, deployment)
	if apierrors.IsNotFound(err) {
		return []controller.UpgradeIssue{unverifiedOperatorIssue(
			fmt.Sprintf("cannot verify operator compatibility: deployment %q was not found", name),
		)}
	}
	if err != nil {
		return []controller.UpgradeIssue{unverifiedOperatorIssue(
			fmt.Sprintf("cannot verify operator compatibility: get deployment %q: %v", name, err),
		)}
	}

	currentRaw := ""
	for _, container := range deployment.Spec.Template.Spec.Containers {
		if container.Name == "manager" {
			currentRaw = operatorImageVersion(container.Image)
			break
		}
	}
	current, err := goversion.NewVersion(currentRaw)
	if err != nil {
		return []controller.UpgradeIssue{unverifiedOperatorIssue(
			fmt.Sprintf("cannot verify operator compatibility: deployment %q image version %q is invalid", name, currentRaw),
		)}
	}

	if current.GreaterThan(target) {
		return []controller.UpgradeIssue{{
			Severity: controller.UpgradeError,
			Reason:   reasonOperatorUpgradeUnsupported,
			Message: fmt.Sprintf(
				"running CloudNativePG %s is newer than target %s; downgrade the provider/operator through a supported release path",
				current.Original(), target.Original(),
			),
		}}
	}
	targetSegments, currentSegments := target.Segments(), current.Segments()
	if targetSegments[0] != currentSegments[0] || targetSegments[1]-currentSegments[1] > 1 {
		return []controller.UpgradeIssue{{
			Severity: controller.UpgradeError,
			Reason:   reasonOperatorUpgradeUnsupported,
			Message: fmt.Sprintf(
				"CloudNativePG %s cannot be upgraded directly to %s; upgrade through each intermediate minor release",
				current.Original(), target.Original(),
			),
		}}
	}
	return nil
}

func unverifiedOperatorIssue(message string) controller.UpgradeIssue {
	return controller.UpgradeIssue{
		Severity: controller.UpgradeWarning,
		Reason:   reasonOperatorUpgradeUnverified,
		Message:  message,
	}
}

func operatorImageVersion(image string) string {
	image, _, _ = strings.Cut(image, "@")
	lastSlash := strings.LastIndex(image, "/")
	tag := image
	if colon := strings.LastIndex(image, ":"); colon > lastSlash {
		tag = image[colon+1:]
	} else {
		return ""
	}
	return strings.TrimPrefix(tag, "v")
}
