package provider

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"

	cnpgv1 "github.com/cloudnative-pg/cloudnative-pg/api/v1"
	"github.com/hashicorp/go-version"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"

	"github.com/openeverest/openeverest/v2/provider-runtime/controller"

	"github.com/openeverest/provider-cloudnative-pg/internal/common"
)

type disruptiveClusterSpec struct {
	ImageName               string                          `json:"image"`
	Resources               corev1.ResourceRequirements     `json:"resources"`
	PriorityClassName       string                          `json:"priorityClassName"`
	Affinity                cnpgv1.AffinityConfiguration    `json:"affinity"`
	Parameters              map[string]string               `json:"parameters,omitempty"`
	AdditionalLibraries     []string                        `json:"additionalLibraries,omitempty"`
	Extensions              []cnpgv1.ExtensionConfiguration `json:"extensions,omitempty"`
	Env                     []corev1.EnvVar                 `json:"env,omitempty"`
	EnvFrom                 []corev1.EnvFromSource          `json:"envFrom,omitempty"`
	ProjectedVolumeTemplate *corev1.ProjectedVolumeSource   `json:"projectedVolumeTemplate,omitempty"`
}

// gateDisruptiveClusterChanges keeps the currently converged pod-driving spec
// until the owner approves the requested maintenance action. Other desired
// fields continue reconciling without being held.
func gateDisruptiveClusterChanges(c *controller.Context, desired *cnpgv1.Cluster) (bool, error) {
	live := &cnpgv1.Cluster{}
	if err := c.Get(live, c.Name()); err != nil {
		if apierrors.IsNotFound(err) {
			return true, nil
		}
		return false, fmt.Errorf("get CloudNativePG Cluster for maintenance gating: %w", err)
	}

	current, target := disruptiveSpec(defaultedCluster(live)), disruptiveSpec(defaultedCluster(desired))
	if equalDisruptiveSpec(current, target) {
		return true, nil
	}

	severity := controller.MaintenanceRollingRestart
	description := "Apply a PostgreSQL pod rollout for changed image, resources, scheduling, configuration, extensions, or OpenTelemetry export"
	if engine := c.Instance().Spec.Components[common.ComponentEngine]; engine.Replicas != nil &&
		*engine.Replicas <= 1 {
		severity = controller.MaintenanceDowntime
	}
	currentMajor, targetMajor := postgresImageMajor(live.Spec.ImageName), postgresImageMajor(desired.Spec.ImageName)
	if currentMajor != 0 && targetMajor != 0 && currentMajor != targetMajor {
		severity = controller.MaintenanceDowntime
		description = fmt.Sprintf("Upgrade PostgreSQL from major %d to %d", currentMajor, targetMajor)
	}

	token := maintenanceToken("postgresql-rollout", current, target)
	if c.RequestMaintenance(token, description, severity) {
		return true, nil
	}
	copyLiveDisruptiveSpec(live, desired)
	return false, nil
}

func disruptiveSpec(cluster *cnpgv1.Cluster) disruptiveClusterSpec {
	return disruptiveClusterSpec{
		ImageName:               cluster.Spec.ImageName,
		Resources:               *cluster.Spec.Resources.DeepCopy(),
		PriorityClassName:       cluster.Spec.PriorityClassName,
		Affinity:                cluster.Spec.Affinity,
		Parameters:              cluster.Spec.PostgresConfiguration.Parameters,
		AdditionalLibraries:     cluster.Spec.PostgresConfiguration.AdditionalLibraries,
		Extensions:              cluster.Spec.PostgresConfiguration.Extensions,
		Env:                     cluster.Spec.Env,
		EnvFrom:                 cluster.Spec.EnvFrom,
		ProjectedVolumeTemplate: cluster.Spec.ProjectedVolumeTemplate,
	}
}

func defaultedCluster(cluster *cnpgv1.Cluster) *cnpgv1.Cluster {
	defaulted := cluster.DeepCopy()
	defaulted.Default()
	return defaulted
}

func equalDisruptiveSpec(a, b disruptiveClusterSpec) bool {
	aj, _ := json.Marshal(a)
	bj, _ := json.Marshal(b)
	return string(aj) == string(bj)
}

func copyLiveDisruptiveSpec(live, desired *cnpgv1.Cluster) {
	preserved := disruptiveSpec(live)
	desired.Spec.ImageName = preserved.ImageName
	desired.Spec.Resources = *preserved.Resources.DeepCopy()
	desired.Spec.PriorityClassName = preserved.PriorityClassName
	desired.Spec.Affinity = preserved.Affinity
	desired.Spec.PostgresConfiguration.Parameters = preserved.Parameters
	desired.Spec.PostgresConfiguration.AdditionalLibraries = slices.Clone(preserved.AdditionalLibraries)
	desired.Spec.PostgresConfiguration.Extensions = slices.Clone(preserved.Extensions)
	desired.Spec.Env = slices.Clone(preserved.Env)
	desired.Spec.EnvFrom = slices.Clone(preserved.EnvFrom)
	if preserved.ProjectedVolumeTemplate != nil {
		desired.Spec.ProjectedVolumeTemplate = preserved.ProjectedVolumeTemplate.DeepCopy()
	} else {
		desired.Spec.ProjectedVolumeTemplate = nil
	}
}

func maintenanceToken(prefix string, current, target disruptiveClusterSpec) string {
	data, _ := json.Marshal(struct {
		Current disruptiveClusterSpec `json:"current"`
		Target  disruptiveClusterSpec `json:"target"`
	}{Current: current, Target: target})
	sum := sha256.Sum256(data)
	return fmt.Sprintf("%s-%x", prefix, sum[:8])
}

func postgresImageMajor(image string) int {
	ver, err := version.NewVersion(operatorImageVersion(image))
	if err != nil {
		return 0
	}
	segments := ver.Segments()
	if len(segments) == 0 {
		return 0
	}
	return segments[0]
}
