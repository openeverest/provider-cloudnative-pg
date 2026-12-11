package provider

import (
	"context"
	"strings"
	"testing"

	barmanapi "github.com/cloudnative-pg/barman-cloud/pkg/api"
	cnpgv1 "github.com/cloudnative-pg/cloudnative-pg/api/v1"
	machineryapi "github.com/cloudnative-pg/machinery/pkg/api"
	barmancloudv1 "github.com/cloudnative-pg/plugin-barman-cloud/api/v1"
	backupv1alpha1 "github.com/openeverest/openeverest/v2/api/backup/v1alpha1"
	commonv1alpha1 "github.com/openeverest/openeverest/v2/api/common/v1alpha1"
	corev1alpha1 "github.com/openeverest/openeverest/v2/api/core/v1alpha1"
	s3class "github.com/openeverest/openeverest/v2/backupstorageclasses/s3"
	"github.com/openeverest/openeverest/v2/provider-runtime/controller"
	"github.com/openeverest/provider-cloudnative-pg/internal/cnpg/barman"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestBuildBackupDeletionJob(t *testing.T) {
	backup := &backupv1alpha1.Backup{
		ObjectMeta: metav1.ObjectMeta{Name: "daily-backup", Namespace: testNamespace},
		Spec: backupv1alpha1.BackupSpec{
			StorageRef: commonv1alpha1.ObjectRef{Name: "minio"},
		},
	}
	cnpgBackup := &cnpgv1.Backup{
		ObjectMeta: metav1.ObjectMeta{Name: backup.Name, Namespace: backup.Namespace},
		Spec:       cnpgv1.BackupSpec{Cluster: cnpgv1.LocalObjectReference{Name: "pg"}},
		Status: cnpgv1.BackupStatus{
			BackupID:        "20260101T120000",
			DestinationPath: "s3://backups/",
			ServerName:      "pg",
		},
	}
	objectStore := &barmancloudv1.ObjectStore{
		ObjectMeta: metav1.ObjectMeta{Name: "minio", Namespace: backup.Namespace},
		Spec: barmancloudv1.ObjectStoreSpec{
			Configuration: barmanapi.BarmanObjectStoreConfiguration{
				EndpointURL:       "http://minio:9000",
				DestinationPath:   "s3://backups/",
				S3AddressingStyle: barmanapi.S3AddressingStylePath,
				BarmanCredentials: barmanapi.BarmanCredentials{AWS: &barmanapi.S3Credentials{
					AccessKeyIDReference: &machineryapi.SecretKeySelector{
						LocalObjectReference: machineryapi.LocalObjectReference{Name: "minio-creds"},
						Key:                  "AWS_ACCESS_KEY_ID",
					},
					SecretAccessKeyReference: &machineryapi.SecretKeySelector{
						LocalObjectReference: machineryapi.LocalObjectReference{Name: "minio-creds"},
						Key:                  "AWS_SECRET_ACCESS_KEY",
					},
				}},
			},
		},
	}

	job, err := buildBackupDeletionJob(
		backup,
		cnpgBackup,
		objectStore.Spec.Configuration,
		"us-east-1",
	)
	if err != nil {
		t.Fatalf("buildBackupDeletionJob: %v", err)
	}
	container := job.Spec.Template.Spec.Containers[0]
	if container.Image != barman.BackupDeletionImage {
		t.Errorf("image = %q", container.Image)
	}
	for _, arg := range []string{
		"--endpoint-url", "http://minio:9000",
		"--cloud-provider", "aws-s3",
		"--addressing-style", "path",
		"--backup-id", "20260101T120000",
		"s3://backups/", "pg",
	} {
		if !containsString(container.Args, arg) {
			t.Errorf("arguments %v do not contain %q", container.Args, arg)
		}
	}
	if got := container.Env[0].ValueFrom.SecretKeyRef.Name; got != "minio-creds" {
		t.Errorf("access key Secret = %q", got)
	}
	if got := container.Env[2].Value; got != "us-east-1" {
		t.Errorf("AWS region = %q", got)
	}
	if job.Spec.BackoffLimit == nil || *job.Spec.BackoffLimit != 0 {
		t.Errorf("backoffLimit = %v, want 0", job.Spec.BackoffLimit)
	}
	pod := job.Spec.Template.Spec
	if pod.SecurityContext == nil || pod.SecurityContext.RunAsNonRoot == nil || !*pod.SecurityContext.RunAsNonRoot ||
		pod.SecurityContext.SeccompProfile == nil || pod.SecurityContext.SeccompProfile.Type != corev1.SeccompProfileTypeRuntimeDefault {
		t.Errorf("pod security context is not restricted: %+v", pod.SecurityContext)
	}
	sc := container.SecurityContext
	if sc == nil || sc.AllowPrivilegeEscalation == nil || *sc.AllowPrivilegeEscalation ||
		sc.Capabilities == nil || len(sc.Capabilities.Drop) != 1 || sc.Capabilities.Drop[0] != "ALL" {
		t.Errorf("container security context is not restricted: %+v", sc)
	}
	if container.Resources.Limits.Memory().IsZero() || container.Resources.Requests.Cpu().IsZero() {
		t.Errorf("resources are not set: %+v", container.Resources)
	}
}

func TestDeletionStorage(t *testing.T) {
	instance := &corev1alpha1.Instance{
		ObjectMeta: metav1.ObjectMeta{Name: "pg", Namespace: testNamespace, UID: "uid-1"},
	}
	bs := &backupv1alpha1.BackupStorage{
		ObjectMeta: metav1.ObjectMeta{Name: "minio", Namespace: testNamespace},
		Spec: backupv1alpha1.BackupStorageSpec{
			BackupStorageClassRef: commonv1alpha1.ObjectRef{Name: s3class.ClassName},
			Location: backupv1alpha1.BackupStorageLocation{
				ObjectStore: &backupv1alpha1.ObjectStoreLocation{Bucket: "backups"},
			},
			Parameters: &runtime.RawExtension{
				Raw: []byte(`{"region":"eu-west-1","endpointURL":"http://minio:9000","forcePathStyle":true,"implementation":"minio"}`),
			},
			Authentication: commonv1alpha1.Authentication{
				Mode:                 s3class.AuthModeAccessKey,
				CredentialsSecretRef: &commonv1alpha1.SecretRef{Name: "minio-creds"},
			},
		},
	}
	creds := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "minio-creds", Namespace: testNamespace},
		Data: map[string][]byte{
			s3class.KeyAWSAccessKeyID:     []byte("id"),
			s3class.KeyAWSSecretAccessKey: []byte("secret"),
		},
	}
	backup := &backupv1alpha1.Backup{
		ObjectMeta: metav1.ObjectMeta{Name: "daily-backup", Namespace: testNamespace},
		Spec:       backupv1alpha1.BackupSpec{StorageRef: commonv1alpha1.ObjectRef{Name: "minio"}},
	}
	cnpgBackup := &cnpgv1.Backup{
		ObjectMeta: metav1.ObjectMeta{Name: backup.Name, Namespace: testNamespace},
		Spec:       cnpgv1.BackupSpec{Cluster: cnpgv1.LocalObjectReference{Name: "pg"}},
		Status: cnpgv1.BackupStatus{
			BackupID:        "20260101T120000",
			DestinationPath: "s3://backups/pg/",
			ServerName:      "pg",
		},
	}

	cl := fake.NewClientBuilder().WithScheme(cleanupScheme(t)).WithObjects(instance, bs, creds).Build()
	c := controller.NewContext(context.Background(), cl, instance, "provider-cloudnative-pg")

	cfg, region, err := deletionStorage(c, backup, cnpgBackup)
	if err != nil {
		t.Fatalf("deletionStorage: %v", err)
	}
	if cfg.S3AddressingStyle != barmanapi.S3AddressingStylePath {
		t.Fatalf("S3AddressingStyle = %q, want %q", cfg.S3AddressingStyle, barmanapi.S3AddressingStylePath)
	}
	if cfg.AWS == nil || cfg.AWS.RegionReference != nil {
		t.Fatalf("deletionStorage must leave RegionReference nil, got %+v", cfg.AWS)
	}
	if region != "eu-west-1" {
		t.Fatalf("region = %q, want %q", region, "eu-west-1")
	}

	job, err := buildBackupDeletionJob(backup, cnpgBackup, cfg, region)
	if err != nil {
		t.Fatalf("buildBackupDeletionJob: %v", err)
	}
	container := job.Spec.Template.Spec.Containers[0]
	hasPathStyle := false
	for i := 0; i+1 < len(container.Args); i++ {
		if container.Args[i] == "--addressing-style" && container.Args[i+1] == "path" {
			hasPathStyle = true
			break
		}
	}
	if !hasPathStyle {
		t.Fatalf("arguments %v do not contain --addressing-style path", container.Args)
	}
	seenRegionEnv := make(map[string]bool, 2)
	for _, env := range container.Env {
		if env.Name == "AWS_REGION" || env.Name == "AWS_DEFAULT_REGION" {
			if env.Value != "eu-west-1" || env.ValueFrom != nil {
				t.Fatalf("%s = %+v, want plain value eu-west-1", env.Name, env)
			}
			seenRegionEnv[env.Name] = true
		}
	}
	if !seenRegionEnv["AWS_REGION"] || !seenRegionEnv["AWS_DEFAULT_REGION"] {
		t.Fatalf("missing region env vars, saw %v in %+v", seenRegionEnv, container.Env)
	}
}

func TestBackupDeletionJobNameLength(t *testing.T) {
	got := backupDeletionJobName(strings.Repeat("x", 100))
	if len(got) > 63 {
		t.Fatalf("name length = %d, want <= 63", len(got))
	}
	if !strings.HasPrefix(got, "delete-backup-") {
		t.Errorf("name = %q, missing prefix", got)
	}
}

func TestJobCompletionConditions(t *testing.T) {
	job := &batchv1.Job{Status: batchv1.JobStatus{Conditions: []batchv1.JobCondition{{
		Type: batchv1.JobComplete, Status: corev1.ConditionTrue,
	}}}}
	if !jobComplete(job) || jobFailed(job) {
		t.Fatal("completed Job condition was not recognized")
	}
	job.Status.Conditions[0].Type = batchv1.JobFailed
	if jobComplete(job) || !jobFailed(job) {
		t.Fatal("failed Job condition was not recognized")
	}
}

func containsString(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}
