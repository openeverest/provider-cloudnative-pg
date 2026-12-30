package provider

import (
	"context"
	"strings"
	"testing"

	cnpgv1 "github.com/cloudnative-pg/cloudnative-pg/api/v1"
	"github.com/cloudnative-pg/cloudnative-pg/pkg/utils"
	oecorev1 "github.com/openeverest/openeverest/api/v2/core/v1"
	"github.com/openeverest/openeverest/provider-runtime/v2/controller"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/openeverest/provider-cloudnative-pg/internal/common"
)

func retentionContext(t *testing.T, params string, objs ...client.Object) *controller.Context {
	t.Helper()
	engine := oecorev1.ComponentSpec{Version: "18.1"}
	if params != "" {
		engine.Parameters = &runtime.RawExtension{Raw: []byte(params)}
	}
	in := &oecorev1.Instance{
		ObjectMeta: metav1.ObjectMeta{Name: "pg", Namespace: testNamespace, UID: "instance-uid"},
		Spec: oecorev1.InstanceSpec{
			Components: map[string]oecorev1.ComponentSpec{common.ComponentEngine: engine},
		},
	}
	cl := fake.NewClientBuilder().WithScheme(cleanupScheme(t)).WithObjects(objs...).Build()
	return controller.NewContext(context.Background(), cl, in, common.ProviderName)
}

// retainedPVC is a volume of instance serial 1, owned by the Cluster if owned.
func retainedPVC(name string, owned bool) *corev1.PersistentVolumeClaim {
	pvc := &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: testNamespace,
			Labels:    map[string]string{utils.ClusterLabelName: "pg"},
			Annotations: map[string]string{
				utils.ClusterSerialAnnotationName: "1",
				utils.PVCStatusAnnotationName:     "ready",
			},
		},
		Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound},
	}
	if owned {
		pvc.OwnerReferences = []metav1.OwnerReference{{
			APIVersion: cnpgv1.SchemeGroupVersion.String(),
			Kind:       cnpgv1.ClusterKind,
			Name:       "pg",
			UID:        "cluster-uid",
			Controller: ptr.To(true),
		}}
	}
	return pvc
}

const retainParams = `{"storageReclaimPolicy":"Retain"}`

// instanceOwned is a Cluster controlled by the Instance.
func instanceOwned() *cnpgv1.Cluster {
	return &cnpgv1.Cluster{
		ObjectMeta: metav1.ObjectMeta{
			Name: "pg", Namespace: testNamespace,
			OwnerReferences: []metav1.OwnerReference{{
				APIVersion: "core.openeverest.io/v1", Kind: "Instance", Name: "pg", UID: "instance-uid",
				Controller: ptr.To(true),
			}},
		},
		Status: cnpgv1.ClusterStatus{PGDataImageInfo: &cnpgv1.ImageInfo{MajorVersion: 18}},
	}
}

func TestCleanupStorageReclaimPolicy(t *testing.T) {
	unowned := instanceOwned()
	unowned.OwnerReferences = nil
	unowned.Annotations = map[string]string{controller.InstanceUIDAnnotation: "instance-uid"}
	foreign := instanceOwned()
	foreign.OwnerReferences = nil
	earlier := unowned.DeepCopy()
	earlier.Annotations[controller.InstanceUIDAnnotation] = "earlier-uid"
	for _, tt := range []struct {
		name     string
		params   string
		cluster  *cnpgv1.Cluster
		retained bool
		deletes  bool
	}{
		{name: "unset", cluster: instanceOwned()},
		{name: "delete", params: `{"storageReclaimPolicy":"Delete"}`, cluster: instanceOwned()},
		{name: "switched from retain", cluster: unowned, deletes: true},
		{name: "retain", params: retainParams, cluster: unowned, retained: true, deletes: true},
		{
			name: "retain next to an invalid parameter", cluster: instanceOwned(), retained: true, deletes: true,
			params: `{"storageReclaimPolicy":"Retain","walStorage":1}`,
		},
		{name: "foreign cluster", cluster: foreign},
		{name: "foreign cluster with retain", params: retainParams, cluster: foreign},
		{name: "cluster of an earlier instance", params: retainParams, cluster: earlier},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c := retentionContext(t, tt.params, tt.cluster.DeepCopy(), retainedPVC("pg-1", true))

			err := deleteCluster(c)
			if tt.deletes != controller.IsWaitError(err) || !tt.deletes && err != nil {
				t.Fatalf("first pass = %v, want the Cluster deleted by the provider: %t", err, tt.deletes)
			}
			pvc := &corev1.PersistentVolumeClaim{}
			if err := c.Get(pvc, "pg-1"); err != nil {
				t.Fatal(err)
			}
			if got := len(pvc.OwnerReferences) == 0; got != tt.retained {
				t.Errorf("volume released = %t, want %t", got, tt.retained)
			}
			if got := pvc.Annotations[common.AnnotationPostgresMajor]; tt.retained && got != "18" {
				t.Errorf("recorded major = %q, want 18", got)
			}
			if tt.deletes {
				if err := deleteCluster(c); err != nil {
					t.Fatalf("second pass = %v, want done", err)
				}
			} else if err := c.Get(&cnpgv1.Cluster{}, "pg"); err != nil {
				t.Errorf("Cluster not left alone: %v", err)
			}
		})
	}
}

func TestClusterOwnership(t *testing.T) {
	for _, tt := range []struct {
		name    string
		params  string
		objects []client.Object
		owners  int
	}{
		{name: "new", owners: 1},
		{name: "existing", objects: []client.Object{instanceOwned()}, owners: 1},
		{name: "new with retain", params: retainParams},
		{name: "switched to retain", params: retainParams, objects: []client.Object{instanceOwned()}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c := retentionContext(t, tt.params, tt.objects...)
			if err := releaseCluster(c); err != nil {
				t.Fatal(err)
			}
			if err := applyCluster(c, &cnpgv1.Cluster{ObjectMeta: c.ObjectMeta("pg")}); err != nil {
				t.Fatal(err)
			}
			live := &cnpgv1.Cluster{}
			if err := c.Get(live, "pg"); err != nil {
				t.Fatal(err)
			}
			if len(live.OwnerReferences) != tt.owners {
				t.Errorf("owners = %v, want %d", live.OwnerReferences, tt.owners)
			}
		})
	}
}

func TestCheckRetainedVolumes(t *testing.T) {
	with := func(change func(*corev1.PersistentVolumeClaim)) *corev1.PersistentVolumeClaim {
		pvc := retainedPVC("pg-1", false)
		change(pvc)
		return pvc
	}
	wal := &cnpgv1.StorageConfiguration{Size: "1Gi"}
	for _, tt := range []struct {
		name    string
		pvcs    []client.Object
		spec    cnpgv1.ClusterSpec
		wantErr string
	}{
		{name: "no volumes"},
		{name: "adoptable", pvcs: []client.Object{retainedPVC("pg-1", false)}},
		{
			name: "adoptable with WAL",
			pvcs: []client.Object{retainedPVC("pg-1", false), retainedPVC("pg-1-wal", false)},
			spec: cnpgv1.ClusterSpec{WalStorage: wal},
		},
		{
			name: "still owned", pvcs: []client.Object{retainedPVC("pg-1", true)},
			wantErr: "to be released or deleted",
		},
		{
			name: "missing WAL volume", pvcs: []client.Object{retainedPVC("pg-1", false)},
			spec: cnpgv1.ClusterSpec{WalStorage: wal}, wantErr: "storage layout",
		},
		{
			name: "WAL volume not in the spec",
			pvcs: []client.Object{retainedPVC("pg-1", false), retainedPVC("pg-1-wal", false)}, wantErr: "storage layout",
		},
		{
			name: "half initialized", wantErr: "never fully initialized",
			pvcs: []client.Object{with(func(p *corev1.PersistentVolumeClaim) {
				p.Annotations[utils.PVCStatusAnnotationName] = "initializing"
			})},
		},
		{
			name: "no serial", wantErr: "annotation",
			pvcs: []client.Object{with(func(p *corev1.PersistentVolumeClaim) {
				delete(p.Annotations, utils.ClusterSerialAnnotationName)
			})},
		},
		{
			name: "other major", wantErr: "PostgreSQL 17 data, not 18",
			pvcs: []client.Object{with(func(p *corev1.PersistentVolumeClaim) {
				p.Annotations[common.AnnotationPostgresMajor] = "17"
			})},
		},
		{
			name: "recovery", pvcs: []client.Object{retainedPVC("pg-1", false)},
			spec:    cnpgv1.ClusterSpec{Bootstrap: &cnpgv1.BootstrapConfiguration{Recovery: &cnpgv1.BootstrapRecovery{}}},
			wantErr: "remove the data source",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c := retentionContext(t, "", tt.pvcs...)
			err := checkRetainedVolumes(c, &cnpgv1.Cluster{ObjectMeta: c.ObjectMeta("pg"), Spec: tt.spec})
			if tt.wantErr == "" && err != nil || tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)) {
				t.Fatalf("error = %v, want %q", err, tt.wantErr)
			}
		})
	}
}
