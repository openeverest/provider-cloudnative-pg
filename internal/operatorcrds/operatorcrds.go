// Package operatorcrds carries the CustomResourceDefinitions of the bundled
// CloudNativePG operator. Helm installs dependency CRDs only on first install.
package operatorcrds

import (
	"bytes"
	"context"
	_ "embed"
	"errors"
	"fmt"
	"io"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	utilyaml "k8s.io/apimachinery/pkg/util/yaml"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const fieldOwner = "provider-cloudnative-pg"

//go:embed crd.yaml
var manifest []byte

// CRDs returns the embedded operator CRDs.
func CRDs() ([]*unstructured.Unstructured, error) {
	decoder := utilyaml.NewYAMLOrJSONDecoder(bytes.NewReader(manifest), 4096)
	var crds []*unstructured.Unstructured
	for {
		crd := &unstructured.Unstructured{}
		if err := decoder.Decode(&crd.Object); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return nil, fmt.Errorf("decode operator CRDs: %w", err)
		}
		if len(crd.Object) == 0 {
			continue
		}
		if crd.GetKind() != "CustomResourceDefinition" {
			return nil, fmt.Errorf("operator CRD manifest holds a %s", crd.GetKind())
		}
		unstructured.RemoveNestedField(crd.Object, "status")
		unstructured.RemoveNestedField(crd.Object, "metadata", "creationTimestamp")
		crds = append(crds, crd)
	}
	return crds, nil
}

// Apply creates or updates every bundled operator CRD by server-side apply.
func Apply(ctx context.Context, c client.Client) error {
	crds, err := CRDs()
	if err != nil {
		return err
	}
	for _, crd := range crds {
		if err := c.Apply(ctx, client.ApplyConfigurationFromUnstructured(crd),
			client.FieldOwner(fieldOwner), client.ForceOwnership); err != nil {
			return fmt.Errorf("apply CRD %s: %w", crd.GetName(), err)
		}
	}
	return nil
}
