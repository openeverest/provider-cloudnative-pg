package provider

import (
	"context"
	"errors"
	"testing"
	"time"

	barmancloudv1 "github.com/cloudnative-pg/plugin-barman-cloud/api/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/discovery"
)

// fakeDiscovery answers ServerResourcesForGroupVersion with one entry of
// answers per call, then keeps repeating the last one.
type fakeDiscovery struct {
	discovery.ServerResourcesInterface
	answers []discoveryAnswer
	calls   int
}

type discoveryAnswer struct {
	kinds []string
	err   error
}

func (f *fakeDiscovery) ServerResourcesForGroupVersion(gv string) (*metav1.APIResourceList, error) {
	a := f.answers[min(f.calls, len(f.answers)-1)]
	f.calls++
	if a.err != nil {
		return nil, a.err
	}
	list := &metav1.APIResourceList{GroupVersion: gv}
	for _, kind := range a.kinds {
		list.APIResources = append(list.APIResources, metav1.APIResource{Kind: kind})
	}
	return list, nil
}

var errGroupMissing = apierrors.NewNotFound(schema.GroupResource{Group: barmancloudv1.GroupVersion.Group}, "")

func TestWatchObjectStores(t *testing.T) {
	watched := func(p *Provider) bool {
		for _, w := range p.Watches() {
			if _, ok := w.Object.(*barmancloudv1.ObjectStore); ok {
				return w.Owned
			}
		}
		return false
	}
	for _, tt := range []struct {
		name    string
		answer  discoveryAnswer
		want    bool
		wantErr bool
	}{
		{name: "served", answer: discoveryAnswer{kinds: []string{"ObjectStore"}}, want: true},
		{name: "plugin not installed", answer: discoveryAnswer{err: errGroupMissing}},
		{name: "group without the kind", answer: discoveryAnswer{kinds: []string{"Other"}}},
		{name: "discovery fails", answer: discoveryAnswer{err: apierrors.NewServiceUnavailable("down")}, wantErr: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			p := New()
			if watched(p) {
				t.Fatal("New watches ObjectStore before the CRD was looked up")
			}
			got, err := p.WatchObjectStores(&fakeDiscovery{answers: []discoveryAnswer{tt.answer}})
			if (err != nil) != tt.wantErr {
				t.Fatalf("error = %v, wantErr %v", err, tt.wantErr)
			}
			if got != tt.want || watched(p) != tt.want {
				t.Errorf("served = %v, watched = %v, want %v", got, watched(p), tt.want)
			}
		})
	}
}

func TestObjectStoreCRDWaiter(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	d := &fakeDiscovery{answers: []discoveryAnswer{
		{err: errGroupMissing},
		{err: apierrors.NewServiceUnavailable("down")},
		{kinds: []string{"ObjectStore"}},
	}}
	if err := objectStoreCRDWaiter(d, time.Millisecond).Start(ctx); !errors.Is(err, ErrObjectStoreInstalled) {
		t.Errorf("error = %v, want ErrObjectStoreInstalled", err)
	}
	if d.calls != 3 {
		t.Errorf("looked %d times, want 3", d.calls)
	}

	cancel()
	missing := &fakeDiscovery{answers: []discoveryAnswer{{err: errGroupMissing}}}
	if err := objectStoreCRDWaiter(missing, time.Hour).Start(ctx); err != nil {
		t.Errorf("error after shutdown = %v, want nil", err)
	}
}
