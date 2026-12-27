// Copyright (C) 2026 The OpenEverest Contributors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
// http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package provider

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	backupv1alpha1 "github.com/openeverest/openeverest/api/v2/backup/v1alpha1"
	"github.com/openeverest/openeverest/provider-runtime/v2/controller"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	cnpgbarmanplugin "github.com/openeverest/provider-cloudnative-pg/definition/backupclasses/cnpg-barman-plugin"
	"github.com/openeverest/provider-cloudnative-pg/internal/openeverestcompat"
)

const (
	backupInfoFile        = "backup.info"
	barmanStatusDone      = "DONE"
	barmanPhysicalBackup  = "physical"
	maxBarmanBackupInfo   = 1 << 20
	barmanInfoReadPadding = 1
)

var errBarmanBackupInfoTooLarge = errors.New("barman backup metadata is too large")

type importS3Client interface {
	s3.ListObjectsV2APIClient
	GetObject(context.Context, *s3.GetObjectInput, ...func(*s3.Options)) (*s3.GetObjectOutput, error)
}

var newImportS3Client = func(
	ctx context.Context, c client.Client, storage *backupv1alpha1.BackupStorage,
) (importS3Client, error) {
	return openeverestcompat.NewS3Client(ctx, c, storage)
}

type barmanBackupInfo struct {
	backupID      string
	serverName    string
	startedAt     time.Time
	completedAt   time.Time
	engineVersion string
}

// ImportBackups discovers completed Barman base backups below the
// BackupStorage prefix.
func (p *Provider) ImportBackups(
	ctx context.Context,
	imp *backupv1alpha1.BackupImport,
	storage *backupv1alpha1.BackupStorage,
) (controller.BackupImportExecutionStatus, error) {
	l := log.FromContext(ctx).WithValues("backupImport", imp.Name, "storage", storage.Name)

	if storage.Spec.Location.ObjectStore == nil {
		return controller.BackupImportExecutionStatus{
			State:   backupv1alpha1.BackupImportStateFailed,
			Message: fmt.Sprintf("BackupStorage %q has no object store location", storage.Name),
		}, nil
	}
	if p.client == nil {
		return controller.BackupImportExecutionStatus{}, errors.New("provider client not set")
	}

	s3c, err := newImportS3Client(ctx, p.client, storage)
	if err != nil {
		return controller.BackupImportExecutionStatus{}, fmt.Errorf("build S3 client: %w", err)
	}

	bucket := storage.Spec.Location.ObjectStore.Bucket
	prefix := backupv1alpha1.BackupKeyPrefix(backupv1alpha1.BackupPathNested, storage.Spec.Location)
	paginator := s3.NewListObjectsV2Paginator(s3c, &s3.ListObjectsV2Input{
		Bucket: aws.String(bucket),
		Prefix: aws.String(prefix),
	})

	var backups []*backupv1alpha1.Backup
	for paginator.HasMorePages() {
		page, pageErr := paginator.NextPage(ctx)
		if pageErr != nil {
			return controller.BackupImportExecutionStatus{}, fmt.Errorf(
				"list objects in bucket %q: %w", bucket, pageErr)
		}
		for _, obj := range page.Contents {
			key := aws.ToString(obj.Key)
			relativeKey := strings.TrimPrefix(key, prefix)
			externalPath, serverName, backupID, ok := barmanBackupLocation(relativeKey)
			if !ok {
				continue
			}

			data, readErr := readBarmanBackupInfo(ctx, s3c, bucket, key)
			if readErr != nil {
				if errors.Is(readErr, errBarmanBackupInfoTooLarge) {
					l.Error(readErr, "skipping oversized Barman backup metadata", "key", key)
					continue
				}
				return controller.BackupImportExecutionStatus{}, fmt.Errorf("read %q: %w", key, readErr)
			}
			info, skipped, parseErr := parseBarmanBackupInfo(data, serverName, backupID)
			if parseErr != nil {
				l.Error(parseErr, "skipping invalid Barman backup metadata", "key", key)
				continue
			}
			if skipped {
				l.V(1).Info("skipping incomplete or unsupported Barman backup", "key", key)
				continue
			}

			backup, buildErr := importedBarmanBackup(imp, externalPath, info)
			if buildErr != nil {
				return controller.BackupImportExecutionStatus{}, fmt.Errorf(
					"build imported backup for %q: %w", key, buildErr)
			}
			backups = append(backups, backup)
		}
	}

	sort.Slice(backups, func(i, j int) bool {
		return backups[i].Spec.Origin.External.Path < backups[j].Spec.Origin.External.Path
	})
	l.Info("discovered Barman backups", "count", len(backups))
	return controller.BackupImportExecutionStatus{
		Backups: backups,
		State:   backupv1alpha1.BackupImportStateSucceeded,
	}, nil
}

// barmanBackupLocation recognizes the object-store layout used by Barman Cloud:
// <archive>/<serverName>/base/<backupID>/backup.info. The external path is the
// backup directory: it uniquely identifies one backup for runtime de-duplication.
// Restore removes the trailing server/base/ID components to recover the archive.
func barmanBackupLocation(key string) (externalPath, serverName, backupID string, ok bool) {
	parts := strings.Split(key, "/")
	for _, part := range parts {
		if part == "" || part == "." || part == ".." {
			return "", "", "", false
		}
	}
	if len(parts) < 5 ||
		parts[len(parts)-1] != backupInfoFile || parts[len(parts)-3] != "base" {
		return "", "", "", false
	}
	archiveParts := parts[:len(parts)-4]
	serverName = parts[len(parts)-4]
	backupID = parts[len(parts)-2]
	if len(archiveParts) == 0 || serverName == "" || backupID == "" {
		return "", "", "", false
	}
	return strings.Join(parts[:len(parts)-1], "/"), serverName, backupID, true
}

func readBarmanBackupInfo(
	ctx context.Context, s3c importS3Client, bucket, key string,
) ([]byte, error) {
	resp, err := s3c.GetObject(ctx, &s3.GetObjectInput{
		Bucket: aws.String(bucket),
		Key:    aws.String(key),
	})
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close() //nolint:errcheck // read-only object body

	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBarmanBackupInfo+barmanInfoReadPadding))
	if err != nil {
		return nil, err
	}
	if len(data) > maxBarmanBackupInfo {
		return nil, fmt.Errorf("%w: limit is %d bytes", errBarmanBackupInfoTooLarge, maxBarmanBackupInfo)
	}
	return data, nil
}

func parseBarmanBackupInfo(
	data []byte, expectedServerName, expectedBackupID string,
) (barmanBackupInfo, bool, error) {
	fields := make(map[string]string)
	scanner := bufio.NewScanner(strings.NewReader(string(data)))
	scanner.Buffer(make([]byte, 1024), maxBarmanBackupInfo)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, found := strings.Cut(line, "=")
		key, value = strings.TrimSpace(key), strings.TrimSpace(value)
		if !found || key == "" {
			return barmanBackupInfo{}, false, fmt.Errorf("invalid metadata line %q", line)
		}
		if _, exists := fields[key]; exists {
			return barmanBackupInfo{}, false, fmt.Errorf("duplicate metadata field %q", key)
		}
		if value == "None" {
			value = ""
		}
		fields[key] = value
	}
	if err := scanner.Err(); err != nil {
		return barmanBackupInfo{}, false, err
	}

	// Only the known DONE metadata format is restorable. Other statuses and
	// future formats are deliberately skipped rather than assigned defaults.
	if fields["status"] != barmanStatusDone {
		return barmanBackupInfo{}, true, nil
	}
	// Barman Cloud records its own logical server name in this field (often
	// "cloud"), while the restore archive is selected by the server component
	// of the object key. The latter is therefore authoritative.
	backupID := fields["backup_id"]
	if backupID != "" && backupID != expectedBackupID {
		return barmanBackupInfo{}, false, fmt.Errorf(
			"backup_id %q does not match archive backup %q", backupID, expectedBackupID)
	}
	startedAt, err := parseBarmanTime(fields["begin_time"])
	if err != nil {
		return barmanBackupInfo{}, false, fmt.Errorf("parse begin_time: %w", err)
	}
	completedAt, err := parseBarmanTime(fields["end_time"])
	if err != nil {
		return barmanBackupInfo{}, false, fmt.Errorf("parse end_time: %w", err)
	}

	return barmanBackupInfo{
		backupID:      expectedBackupID,
		serverName:    expectedServerName,
		startedAt:     startedAt,
		completedAt:   completedAt,
		engineVersion: parsePostgresVersion(fields["version"]),
	}, false, nil
}

func parseBarmanTime(value string) (time.Time, error) {
	if value == "" {
		return time.Time{}, errors.New("timestamp is missing")
	}
	for _, layout := range []string{
		time.RFC3339Nano,
		"2006-01-02 15:04:05.999999999Z07:00",
		"2006-01-02 15:04:05.999999999-0700",
		"2006-01-02 15:04:05Z07:00",
		"2006-01-02 15:04:05-0700",
	} {
		if parsed, err := time.Parse(layout, value); err == nil {
			return parsed.UTC(), nil
		}
	}
	return time.Time{}, fmt.Errorf("unsupported timestamp %q", value)
}

// parsePostgresVersion translates Barman's version field, which upstream
// documents as PostgreSQL's server_version_num, to the major version used by
// compatibility checks. It is best-effort: malformed or implausible values are
// left empty instead of making an otherwise restorable backup unavailable.
func parsePostgresVersion(value string) string {
	if value == "" {
		return ""
	}
	version, err := strconv.Atoi(value)
	if err != nil || version < 80200 || version >= 1000000 {
		return ""
	}
	major := version / 10000
	if major < 10 {
		minor := version / 100 % 100
		if minor == 0 {
			return ""
		}
		return fmt.Sprintf("%d.%d", major, minor)
	}
	return strconv.Itoa(major)
}

func importedBarmanBackup(
	imp *backupv1alpha1.BackupImport,
	externalPath string,
	info barmanBackupInfo,
) (*backupv1alpha1.Backup, error) {
	params, err := json.Marshal(cnpgbarmanplugin.CnpgBarmanPluginBackupConfig{
		ServerName: info.serverName,
		BackupID:   info.backupID,
	})
	if err != nil {
		return nil, err
	}
	return &backupv1alpha1.Backup{
		ObjectMeta: metav1.ObjectMeta{
			Name:      importedBarmanBackupName(imp.Spec.StorageRef.Name, externalPath),
			Namespace: imp.Namespace,
		},
		Spec: backupv1alpha1.BackupSpec{
			Origin: backupv1alpha1.BackupOrigin{
				Type: backupv1alpha1.BackupOriginTypeExternal,
				External: &backupv1alpha1.BackupOriginExternal{
					Path:        externalPath,
					StartedAt:   metav1.NewTime(info.startedAt),
					CompletedAt: metav1.NewTime(info.completedAt),
					SourceMetadata: &backupv1alpha1.BackupSourceMetadata{
						EngineVersion: info.engineVersion,
						BackupType:    barmanPhysicalBackup,
					},
				},
			},
			ClassRef:       imp.Spec.ClassRef,
			StorageRef:     imp.Spec.StorageRef,
			DeletionPolicy: backupv1alpha1.BackupDeletionPolicyRetain,
			Parameters:     &runtime.RawExtension{Raw: params},
		},
	}, nil
}

func importedBarmanBackupName(storageName, externalPath string) string {
	h := fnv.New64a()
	_, _ = h.Write([]byte(storageName))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(externalPath))
	return fmt.Sprintf("import-%016x", h.Sum64())
}
