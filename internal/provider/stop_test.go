package provider

import (
	"context"
	"testing"

	cnpgv1 "github.com/cloudnative-pg/cloudnative-pg/api/v1"
	"github.com/cloudnative-pg/cloudnative-pg/pkg/reconciler/hibernation"
	"github.com/cloudnative-pg/cloudnative-pg/pkg/utils"
	corev1alpha1 "github.com/openeverest/openeverest/v2/api/core/v1alpha1"
	"github.com/openeverest/openeverest/v2/provider-runtime/controller"
	appsv1 "k8s.io/api/apps/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/openeverest/provider-cloudnative-pg/internal/common"
)

func stoppedInstance(stopped bool, proxy bool) *corev1alpha1.Instance {
	in := &corev1alpha1.Instance{
		ObjectMeta: metav1.ObjectMeta{Name: "pg", Namespace: testNamespace},
		Spec: corev1alpha1.InstanceSpec{
			Lifecycle: &corev1alpha1.InstanceLifecycleSpec{
				RunPolicy: corev1alpha1.InstanceLifecycleRunPolicyRunning,
			},
		},
	}
	if stopped {
		in.Spec.Lifecycle.RunPolicy = corev1alpha1.InstanceLifecycleRunPolicyStopped
	}
	if proxy {
		in.Spec.Components = map[string]corev1alpha1.ComponentSpec{common.ComponentProxy: {Replicas: ptr.To(int32(2))}}
	}
	return in
}

func stopContext(t *testing.T, in *corev1alpha1.Instance, objs ...client.Object) *controller.Context {
	t.Helper()
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{cnpgv1.AddToScheme, appsv1.AddToScheme} {
		if err := add(scheme); err != nil {
			t.Fatal(err)
		}
	}
	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(objs...).Build()
	return controller.NewContext(context.Background(), cl, in, common.ProviderName)
}

func TestApplyStop(t *testing.T) {
	for _, tt := range []struct {
		name string
		in   *corev1alpha1.Instance
		want string
	}{
		{name: "stopped", in: stoppedInstance(true, false), want: "on"},
		{name: "running", in: stoppedInstance(false, false)},
		{name: "never configured", in: &corev1alpha1.Instance{ObjectMeta: metav1.ObjectMeta{Name: "pg", Namespace: testNamespace}}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			pg := &cnpgv1.Cluster{}
			applyStop(stopContext(t, tt.in), pg)
			got, set := pg.Annotations[utils.HibernationAnnotationName]
			// Not rendering the annotation lets server-side apply remove it.
			if got != tt.want || set != (tt.want != "") {
				t.Fatalf("hibernation annotation = %q (set %v), want %q", got, set, tt.want)
			}
		})
	}
}

func TestBuildPoolerStopsWhileStopped(t *testing.T) {
	for stopped, want := range map[bool]int32{true: 0, false: 2} {
		in := stoppedInstance(stopped, true)
		c := stopContext(t, in)
		pooler := buildPooler(c, in.Spec.Components[common.ComponentProxy], mustProxyParams(t, c), false,
			poolerName(c.Name()), cnpgv1.PoolerTypeRW)
		if *pooler.Spec.Instances != want {
			t.Errorf("stopped %v: instances = %d, want %d", stopped, *pooler.Spec.Instances, want)
		}
	}
}

func hibernatingCluster(annotated bool, cond *metav1.Condition) *cnpgv1.Cluster {
	pg := readyCluster(&cnpgv1.Cluster{})
	if annotated {
		pg.Annotations = map[string]string{utils.HibernationAnnotationName: "on"}
	}
	if cond != nil {
		cond.Type = hibernation.HibernationConditionType
		pg.Status.Conditions = append(pg.Status.Conditions, *cond)
	}
	return pg
}

func TestStatusWhileStopped(t *testing.T) {
	hibernated := &metav1.Condition{Status: metav1.ConditionTrue, Reason: hibernation.HibernationConditionReasonHibernated}
	for _, tt := range []struct {
		name        string
		proxy       bool
		readOnly    bool
		cluster     *cnpgv1.Cluster
		objs        []client.Object
		wantMessage string
		wantStopped bool
		wantReady   bool
	}{
		{
			name:        "annotation not applied yet",
			cluster:     hibernatingCluster(false, nil),
			wantMessage: "waiting for CloudNativePG to start hibernating the cluster",
		},
		{
			name:        "operator not reconciled yet",
			cluster:     hibernatingCluster(true, nil),
			wantMessage: "waiting for CloudNativePG to start hibernating the cluster",
		},
		{
			name: "operator stopping pods",
			cluster: hibernatingCluster(true, &metav1.Condition{
				Status: metav1.ConditionFalse, Reason: hibernation.HibernationConditionReasonWaitingPodsDeletion, Message: "Waiting for pg-1 to be deleted",
			}),
			wantMessage: "CloudNativePG: Waiting for pg-1 to be deleted",
		},
		{
			name:        "hibernated",
			cluster:     hibernatingCluster(true, hibernated),
			wantMessage: "the engine is stopped",
			wantStopped: true,
			wantReady:   true,
		},
		{
			name:        "hibernated, PgBouncer still stopping",
			proxy:       true,
			cluster:     hibernatingCluster(true, hibernated),
			objs:        []client.Object{poolerDeployment(poolerName("pg"), 1)},
			wantMessage: "waiting for PgBouncer pods to stop (1 left)",
		},
		{
			name:        "hibernated, read-only PgBouncer still stopping",
			proxy:       true,
			readOnly:    true,
			cluster:     hibernatingCluster(true, hibernated),
			objs:        []client.Object{poolerDeployment(poolerName("pg"), 0), poolerDeployment(poolerROName("pg"), 1)},
			wantMessage: "waiting for PgBouncer pods to stop (1 left)",
		},
		{
			name:        "hibernated with PgBouncer stopped",
			proxy:       true,
			cluster:     hibernatingCluster(true, hibernated),
			objs:        []client.Object{poolerDeployment(poolerName("pg"), 0)},
			wantMessage: "the engine is stopped",
			wantStopped: true,
			wantReady:   true,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			tt.cluster.Name, tt.cluster.Namespace = "pg", testNamespace
			in := stoppedInstance(true, tt.proxy)
			if tt.readOnly {
				proxy := in.Spec.Components[common.ComponentProxy]
				proxy.Parameters = &runtime.RawExtension{Raw: []byte(`{"readOnly":true}`)}
				in.Spec.Components[common.ComponentProxy] = proxy
			}
			c := stopContext(t, in, append(tt.objs, tt.cluster)...)
			got, err := (&Provider{}).Status(c)
			if err != nil {
				t.Fatal(err)
			}
			if got.Stopped != tt.wantStopped || got.Converged != tt.wantReady || got.Message != tt.wantMessage {
				t.Fatalf("status = stopped %v, converged %v, %q; want stopped %v, converged %v, %q",
					got.Stopped, got.Converged, got.Message, tt.wantStopped, tt.wantReady, tt.wantMessage)
			}
		})
	}
}

func TestStatusStoppedButFailed(t *testing.T) {
	pg := hibernatingCluster(true, nil)
	pg.Name, pg.Namespace = "pg", testNamespace
	pg.Status.Phase = cnpgv1.PhaseUnrecoverable
	got, err := (&Provider{}).Status(stopContext(t, stoppedInstance(true, false), pg))
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Problems) != 1 || got.Problems[0].Reason != reasonUnrecoverable {
		t.Fatalf("problems = %+v, want unrecoverable", got.Problems)
	}
}
