package provider

import (
	"bytes"
	"context"
	"errors"
	"io"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	backupv1alpha1 "github.com/openeverest/openeverest/v2/api/backup/v1alpha1"
	commonv1alpha1 "github.com/openeverest/openeverest/v2/api/common/v1alpha1"
	"github.com/openeverest/provider-cloudnative-pg/internal/cnpg/barman"
)

type fakeImportS3 struct {
	objects  map[string]string
	pageSize int
	listed   int
}

func (f *fakeImportS3) ListObjectsV2(
	_ context.Context, in *s3.ListObjectsV2Input, _ ...func(*s3.Options),
) (*s3.ListObjectsV2Output, error) {
	f.listed++
	var keys []string
	for key := range f.objects {
		if strings.HasPrefix(key, aws.ToString(in.Prefix)) {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	start := 0
	if in.ContinuationToken != nil {
		start, _ = strconv.Atoi(aws.ToString(in.ContinuationToken))
	}
	end := min(start+f.pageSize, len(keys))
	out := &s3.ListObjectsV2Output{}
	for _, key := range keys[start:end] {
		out.Contents = append(out.Contents, s3types.Object{
			Key:  aws.String(key),
			Size: aws.Int64(int64(len(f.objects[key]))),
		})
	}
	if end < len(keys) {
		out.IsTruncated = aws.Bool(true)
		out.NextContinuationToken = aws.String(strconv.Itoa(end))
	}
	return out, nil
}

func (f *fakeImportS3) GetObject(
	_ context.Context, in *s3.GetObjectInput, _ ...func(*s3.Options),
) (*s3.GetObjectOutput, error) {
	data, ok := f.objects[aws.ToString(in.Key)]
	if !ok {
		return nil, errors.New("no such key")
	}
	return &s3.GetObjectOutput{Body: io.NopCloser(bytes.NewBufferString(data))}, nil
}

func useFakeImportS3(t *testing.T, f *fakeImportS3) {
	t.Helper()
	original := newImportS3Client
	newImportS3Client = func(
		context.Context, client.Client, *backupv1alpha1.BackupStorage,
	) (importS3Client, error) {
		return f, nil
	}
	t.Cleanup(func() { newImportS3Client = original })
}

func barmanImport() *backupv1alpha1.BackupImport {
	return &backupv1alpha1.BackupImport{
		ObjectMeta: metav1.ObjectMeta{Name: "import", Namespace: "ns"},
		Spec: backupv1alpha1.BackupImportSpec{
			ClassRef:   commonv1alpha1.ObjectRef{Name: barman.BackupClassName},
			StorageRef: commonv1alpha1.ObjectRef{Name: "s3"},
		},
	}
}

func barmanStorage() *backupv1alpha1.BackupStorage {
	return &backupv1alpha1.BackupStorage{
		ObjectMeta: metav1.ObjectMeta{Name: "s3", Namespace: "ns"},
		Spec: backupv1alpha1.BackupStorageSpec{
			Location: backupv1alpha1.BackupStorageLocation{
				ObjectStore: &backupv1alpha1.ObjectStoreLocation{
					Bucket: "backups",
					Prefix: "team",
				},
			},
		},
	}
}

func completeBarmanInfo(_ string, _ string) string {
	// Shape and values mirror a CloudNativePG/Barman Cloud backup.info. In
	// particular, backup.info has no backup_id (the ID comes from the key)
	// and server_name is Barman's internal "cloud" name, not the archive
	// server component in the key.
	return strings.Join([]string{
		"backup_label='START WAL LOCATION: 0/7000028 (file 000000010000000000000007)\\nCHECKPOINT LOCATION: 0/7000060\\nBACKUP METHOD: streamed\\nBACKUP FROM: primary\\nSTART TIME: 2026-02-20 18:00:04 UTC\\nLABEL: Barman backup cloud 20260220T180004\\nSTART TIMELINE: 1\\n'",
		"backup_name=backup-20260220T180004",
		"begin_offset=40",
		"begin_time=2026-02-20 18:00:04.123456+00:00",
		"begin_wal=000000010000000000000007",
		"begin_xlog=0/7000028",
		"children_backup_ids=None",
		"cluster_size=3940680449",
		"compression=None",
		"config_file=/var/lib/postgresql/data/pgdata/postgresql.conf",
		"copy_stats={'total_time': 302.530865, 'number_of_workers': 2}",
		"data_checksums=off",
		"deduplicated_size=None",
		"encryption=None",
		"end_offset=2912888",
		"end_time=2026-02-20 18:05:06.654321+00:00",
		"end_wal=000000010000000000000008",
		"end_xlog=0/8000028",
		"error=None",
		"hba_file=/var/lib/postgresql/data/pgdata/pg_hba.conf",
		"ident_file=/var/lib/postgresql/data/pgdata/pg_ident.conf",
		"included_files=['/var/lib/postgresql/data/pgdata/custom.conf']",
		"mode=None",
		"parent_backup_id=None",
		"pgdata=/var/lib/postgresql/data/pgdata",
		"server_name=cloud",
		"size=None",
		"status=DONE",
		"summarize_wal=off",
		"systemid=7561876570038968342",
		"tablespaces=None",
		"timeline=1",
		"version=170006",
		"xlog_segment_size=16777216",
		"",
	}, "\n")
}

func TestImportBackups(t *testing.T) {
	const archive = "team/backups/ns/source/uid/s3"
	const server = "source"
	const first = "20260220T180004"
	const second = "20260221T180004"

	f := &fakeImportS3{
		pageSize: 1,
		objects: map[string]string{
			archive + "/" + server + "/base/" + first + "/backup.info":  completeBarmanInfo(first, server),
			archive + "/" + server + "/base/" + second + "/backup.info": completeBarmanInfo(second, server),
			archive + "/" + server + "/base/started/backup.info": strings.Replace(
				completeBarmanInfo("started", server), "status=DONE", "status=STARTED", 1),
			archive + "/" + server + "/base/invalid/backup.info": strings.Replace(
				completeBarmanInfo("invalid", server), "status=DONE", "status=FAILED", 1),
			archive + "/" + server + "/base/json/backup.info": `{"status":"DONE"}`,
			archive + "/" + server + "/base/large/backup.info": strings.Repeat(
				"x", maxBarmanBackupInfo+barmanInfoReadPadding),
			"outside/" + server + "/base/" + first + "/backup.info": completeBarmanInfo(first, server),
		},
	}
	useFakeImportS3(t, f)
	p := &Provider{client: fake.NewClientBuilder().Build()}

	out, err := p.ImportBackups(context.Background(), barmanImport(), barmanStorage())
	require.NoError(t, err)
	require.Equal(t, backupv1alpha1.BackupImportStateSucceeded, out.State)
	require.Len(t, out.Backups, 2)
	assert.Greater(t, f.listed, 1, "listing should be paginated")

	paths := []string{
		out.Backups[0].Spec.Origin.External.Path,
		out.Backups[1].Spec.Origin.External.Path,
	}
	assert.Equal(t, []string{
		"backups/ns/source/uid/s3/source/base/20260220T180004",
		"backups/ns/source/uid/s3/source/base/20260221T180004",
	}, paths)
	assert.NotEqual(t, out.Backups[0].Name, out.Backups[1].Name)
	assert.Equal(t, importedBarmanBackupName("s3", paths[0]), out.Backups[0].Name)
	assert.Equal(t, "17", out.Backups[0].Spec.Origin.External.SourceMetadata.EngineVersion)
	assert.Equal(t, barmanPhysicalBackup, out.Backups[0].Spec.Origin.External.SourceMetadata.BackupType)
	assert.Equal(t, backupv1alpha1.BackupDeletionPolicyRetain, out.Backups[0].Spec.DeletionPolicy)
	assert.True(t, time.Date(2026, 2, 20, 18, 0, 4, 123456000, time.UTC).
		Equal(out.Backups[0].Spec.Origin.External.StartedAt.Time))

	cfg, err := barman.DecodeBackupConfig(out.Backups[0])
	require.NoError(t, err)
	assert.Equal(t, server, cfg.ServerName)
	assert.Equal(t, first, cfg.BackupID)

	again, err := p.ImportBackups(context.Background(), barmanImport(), barmanStorage())
	require.NoError(t, err)
	assert.Equal(t, out.Backups[0].Name, again.Backups[0].Name)
}

func TestParseBarmanBackupInfoRejectsUnknownAndUntrustedMetadata(t *testing.T) {
	t.Run("oversized metadata is bounded", func(t *testing.T) {
		data := strings.Repeat("x", maxBarmanBackupInfo+1)
		_, _, err := parseBarmanBackupInfo([]byte(data), "source", "id")
		require.Error(t, err)
	})
	t.Run("unknown format is skipped explicitly", func(t *testing.T) {
		_, skipped, err := parseBarmanBackupInfo([]byte(`{"status":"DONE"}`), "source", "id")
		require.Error(t, err)
		assert.False(t, skipped)
	})
	t.Run("missing PostgreSQL version is best effort", func(t *testing.T) {
		data := strings.Replace(completeBarmanInfo("id", "source"), "version=170006\n", "", 1)
		info, skipped, err := parseBarmanBackupInfo([]byte(data), "source", "id")
		require.NoError(t, err)
		assert.False(t, skipped)
		assert.Empty(t, info.engineVersion)
	})
	t.Run("invalid PostgreSQL version is best effort", func(t *testing.T) {
		data := strings.Replace(completeBarmanInfo("id", "source"), "version=170006", "version=2", 1)
		info, skipped, err := parseBarmanBackupInfo([]byte(data), "source", "id")
		require.NoError(t, err)
		assert.False(t, skipped)
		assert.Empty(t, info.engineVersion)
	})
	t.Run("missing completion time is not fabricated", func(t *testing.T) {
		data := strings.Replace(completeBarmanInfo("id", "source"), "end_time=2026-02-20 18:05:06.654321+00:00\n", "", 1)
		_, _, err := parseBarmanBackupInfo([]byte(data), "source", "id")
		assert.ErrorContains(t, err, "end_time")
	})
	t.Run("non-completed backup is skipped", func(t *testing.T) {
		data := strings.Replace(completeBarmanInfo("id", "source"), "status=DONE", "status=SYNCING", 1)
		_, skipped, err := parseBarmanBackupInfo([]byte(data), "source", "id")
		require.NoError(t, err)
		assert.True(t, skipped)
	})
}

func TestImportBackupsRequiresObjectStore(t *testing.T) {
	p := &Provider{client: fake.NewClientBuilder().Build()}
	storage := barmanStorage()
	storage.Spec.Location.ObjectStore = nil
	out, err := p.ImportBackups(context.Background(), barmanImport(), storage)
	require.NoError(t, err)
	assert.Equal(t, backupv1alpha1.BackupImportStateFailed, out.State)
}
