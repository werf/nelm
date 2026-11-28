package release

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	helmrel "github.com/werf/nelm/v2/pkg/helm/pkg/release"
	helmreleasecommon "github.com/werf/nelm/v2/pkg/helm/pkg/release/common"
	"github.com/werf/nelm/v2/pkg/log"
)

func (s *releaseStorage) CheckMutation(ctx context.Context, name string, opts CheckMutationOptions) (CheckMutationResult, error) {
	var result CheckMutationResult

	err := s.withHistoryMetadata(name, func(metadata *historyMetadata) error {
		if metadata != nil {
			metadata.readOnly = opts.ReadOnly
			if !metadata.loaded {
				metadata = nil
			}
		}

		var err error

		result, err = s.checkMutation(ctx, name, opts, metadata)

		return err
	})

	return result, err
}

func (s *releaseStorage) checkMutation(ctx context.Context, name string, opts CheckMutationOptions, metadata *historyMetadata) (CheckMutationResult, error) {
	var result CheckMutationResult

	b, ok := s.backend.(*kubeStorageBackend)
	if !ok {
		return result, nil
	}

	if metadata == nil {
		objects, orphans, err := s.revisionSnapshot(ctx, name, true)
		if err != nil {
			return result, err
		}

		metadata = &historyMetadata{name: name, objects: objects, orphans: orphans}
	}

	sources := map[int]*storedObject{}
	heads := map[int]*storedObject{}

	var latest, lastSuccess int

	for _, obj := range slices.Concat(metadata.objects, metadata.orphans) {
		r, valid, err := logicalObjectRevision(obj)
		if err != nil {
			return result, err
		}

		if !valid {
			continue
		}

		latest = max(latest, r.Version)
		if r.Multipart && r.StoragePhase == multipartPhasePublished && !r.Deleting && r.Status == helmreleasecommon.StatusDeployed.String() {
			sources[r.Version] = obj
		}

		if r.Multipart && r.HeadStatus == helmreleasecommon.StatusUninstalling.String() && r.Status != r.HeadStatus {
			log.Default.Warn(ctx, "Release %q revision %d: ignored an unsuccessful Helm uninstall; using saved Nelm state", name, r.Version)
		}

		marker, marked := obj.Annotations[storageAnnotationReleaseVersion]
		if !r.Multipart && !marked {
			heads[r.Version] = obj
		}

		native := r.Multipart && obj.head != nil && !r.PayloadAbsent || !r.Multipart && marker == storageAnnotationReleaseVersionV1
		if native && (r.Status == helmreleasecommon.StatusDeployed.String() || r.Status == helmreleasecommon.StatusSuperseded.String()) {
			lastSuccess = max(lastSuccess, r.Version)
		}
	}

	pendingAfterMultipart := func(version int) bool {
		head := heads[version]

		return head != nil && head.Labels[storageLabelStatus] == helmreleasecommon.StatusPendingRollback.String() && sources[version-1] != nil
	}

	for _, version := range slices.Backward(slices.Sorted(maps.Keys(heads))) {
		if version <= lastSuccess {
			break
		}

		status := heads[version].Labels[storageLabelStatus]

		head := heads[version-1]
		if head == nil || sources[version-2] == nil {
			continue
		}

		superseded := head.Labels[storageLabelStatus] == helmreleasecommon.StatusSuperseded.String() && status == helmreleasecommon.StatusFailed.String()
		if !superseded && (!pendingAfterMultipart(version-1) || (status != helmreleasecommon.StatusDeployed.String() && status != helmreleasecommon.StatusFailed.String())) {
			continue
		}

		body := head
		if body.Body == nil {
			var err error

			body, err = b.get(ctx, head.Namespace, head.Key)
			if err != nil {
				return result, fmt.Errorf("inspect Helm rollback revision %d: %w", version-1, err)
			}
		}

		if body.UID != head.UID || body.ResourceVersion != head.ResourceVersion {
			return result, fmt.Errorf("helm rollback revision %d changed since the history was read; retry the command", version-1)
		}

		var diagnostic helmHeadDiagnostic
		if err := decodeReleaseBody(body.Body, &diagnostic); err != nil {
			return result, fmt.Errorf("inspect Helm rollback revision %d: %w", version-1, err)
		}

		if diagnostic.Manifest == multipartManifest {
			continue
		}

		if diagnostic.Chart != nil && diagnostic.Chart.Metadata != nil {
			if _, marked := diagnostic.Chart.Metadata.Annotations[multipartOriginAnnotation]; marked {
				continue
			}
		}

		if superseded {
			if diagnostic.Info == nil {
				continue
			}

			var target int
			if diagnostic.Info.RollbackRevision != nil {
				target = *diagnostic.Info.RollbackRevision
			} else {
				k, err := strconv.Atoi(strings.TrimPrefix(diagnostic.Info.Description, "Rollback to "))
				if err != nil || diagnostic.Info.Description != "Rollback to "+strconv.Itoa(k) {
					continue
				}

				target = k
			}

			if target < 1 || target >= version-2 {
				continue
			}
		}

		if opts.RollbackRevision != version-2 {
			return result, fmt.Errorf("release %q has an interrupted Helm rollback followed by revision %d; use Nelm to roll back explicitly to revision %d", name, version, version-2)
		}

		var err error

		result.RecoverySource, err = b.loadRecoverySource(ctx, sources[version-2])
		if err != nil {
			return result, fmt.Errorf("load multipart rollback source revision %d: %w", version-2, err)
		}

		result.rescueUID = sources[version-2].UID

		return result, nil
	}

	if pendingAfterMultipart(latest) {
		if !opts.ReadOnly {
			if !opts.ReleaseLocked {
				return result, fmt.Errorf("cleaning interrupted Helm rollback revision %d requires the release lock", latest)
			}

			if err := b.deleteMultipartObject(ctx, heads[latest]); err != nil {
				return result, fmt.Errorf("remove interrupted Helm rollback revision %d: %w", latest, err)
			}

			metadata.objects = slices.DeleteFunc(metadata.objects, func(obj *storedObject) bool { return obj == heads[latest] })
		}

		result.IgnoredRevision = latest
		log.Default.Warn(ctx, "Ignoring interrupted Helm rollback of release %q at revision %d", name, latest)
	}

	return result, nil
}

func (b *kubeStorageBackend) loadRecoverySource(ctx context.Context, source *storedObject) (helmrel.Accessor, error) {
	obj, err := b.get(ctx, source.Namespace, source.Key)
	if err != nil {
		return nil, err
	}

	if source.UID == "" || obj.UID != source.UID || obj.ResourceVersion != source.ResourceVersion {
		return nil, fmt.Errorf("multipart rollback source %q changed since the history was read", source.Key)
	}

	state, err := decodeMultipartState(obj)
	if err != nil {
		return nil, err
	}

	if state.Deleting {
		return nil, deletingRevisionError(Revision{Name: state.Name, Namespace: state.Namespace, Version: state.Revision, Multipart: true})
	}

	data, err := b.loadMultipartData(ctx, obj, state, LoadRevisionOptions{Resources: true, Config: true, Defaults: true, Archive: true})
	if err != nil {
		return nil, err
	}

	return FullRevisionAccessor(ctx, data)
}
