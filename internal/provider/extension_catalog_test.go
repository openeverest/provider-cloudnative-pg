package provider

import (
	"context"
	"slices"
	"testing"

	cnpgv1 "github.com/cloudnative-pg/cloudnative-pg/api/v1"
	corev1alpha1 "github.com/openeverest/openeverest/v2/api/core/v1alpha1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/event"

	"github.com/openeverest/provider-cloudnative-pg/internal/common"
)

func TestInstancesOfExtensionCatalog(t *testing.T) {
	instance := func(name, provider, parameters string) client.Object {
		in := &corev1alpha1.Instance{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "ns"}}
		in.Spec.ProviderRef.Name = provider
		in.Spec.Components = map[string]corev1alpha1.ComponentSpec{
			common.ComponentEngine: {Parameters: &runtime.RawExtension{Raw: []byte(parameters)}},
		}
		return in
	}
	p := New()
	p.SetClient(fake.NewClientBuilder().WithScheme(cleanupScheme(t)).WithObjects(
		instance("toggle", common.ProviderName, `{"extensions":{"postgis":{"enabled":true}}}`),
		instance("custom", common.ProviderName, `{"extensions":{"custom":[{"name":"h3"}]}}`),
		instance("own-image", common.ProviderName, `{"extensions":{"custom":[{"name":"own","image":{"reference":"example.com/own"}}]}}`),
		instance("bundled", common.ProviderName, `{"extensions":{"pgvector":{"enabled":true}}}`),
		instance("other-provider", "other", `{"extensions":{"postgis":{"enabled":true}}}`),
	).Build())

	var got []string
	for _, request := range p.instancesOfExtensionCatalog(context.Background(), nil) {
		got = append(got, request.String())
	}
	slices.Sort(got)
	if want := []string{"ns/custom", "ns/toggle"}; !slices.Equal(got, want) {
		t.Fatalf("instances = %v, want %v", got, want)
	}
}

func TestExtensionCatalogChanged(t *testing.T) {
	catalog := func(name string, generation int64, sqlVersion string) *cnpgv1.ClusterImageCatalog {
		return &cnpgv1.ClusterImageCatalog{ObjectMeta: metav1.ObjectMeta{
			Name: name, Generation: generation, Annotations: map[string]string{"sql-version": sqlVersion},
		}}
	}
	p := New()
	name := p.extensionCatalog
	for _, tt := range []struct {
		name     string
		old, new *cnpgv1.ClusterImageCatalog
		want     bool
	}{
		{"images", catalog(name, 1, "1"), catalog(name, 2, "1"), true},
		{"SQL version only", catalog(name, 1, "1"), catalog(name, 1, "2"), true},
		{"nothing", catalog(name, 1, "1"), catalog(name, 1, "1"), false},
		{"another catalog", catalog("other", 1, "1"), catalog("other", 2, "1"), false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := p.extensionCatalogChanged().Update(event.UpdateEvent{ObjectOld: tt.old, ObjectNew: tt.new}); got != tt.want {
				t.Fatalf("changed = %t, want %t", got, tt.want)
			}
		})
	}
}
