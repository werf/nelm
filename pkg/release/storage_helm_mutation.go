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

func (s *ReleaseStorage) handleFailedHelmOperations(ctx context.Context, name string, metadata *historyMetadata, opts HandleFailedHelmOperationsOptions) (handleFailedHelmOperationsResult, error) {
	var result handleFailedHelmOperationsResult

	if err := metadata.require(name); err != nil {
		return result, fmt.Errorf("check history before Helm rollback recovery: %w", err)
	}

	metadata.readOnly = opts.ReadOnly

	b, ok := s.backend.(*kubeStorageBackend)
	if !ok {
		return result, nil
	}

	sources := map[int]*storedObject{}
	heads := map[int]*storedObject{}

	var latest, lastSuccess int

	for _, objects := range metadata.objects() {
		obj := objects.primary()

		r, valid, err := logicalObjectRevision(objects)
		if err != nil {
			return result, fmt.Errorf("read revision from storage object %q: %w", obj.Key, err)
		}

		if !valid {
			continue
		}

		latest = max(latest, r.Version)
		if r.Multipart && !r.Deleting && r.Status == helmreleasecommon.StatusDeployed.String() {
			sources[r.Version] = obj
		}

		if r.Multipart && r.HeadStatus == helmreleasecommon.StatusUninstalling.String() && r.Status != r.HeadStatus {
			log.Default.Warn(ctx, "Release %q revision %d: ignored an unsuccessful Helm uninstall; using saved Nelm state", name, r.Version)
		}

		marker, marked := obj.Annotations[storageAnnotationReleaseVersion]
		if !r.Multipart && !marked {
			heads[r.Version] = obj
		}

		native := r.Multipart && objects.multipartState != nil && !r.PayloadAbsent || !r.Multipart && marker == storageAnnotationReleaseVersionV1
		if native && (r.Status == helmreleasecommon.StatusDeployed.String() || r.Status == helmreleasecommon.StatusSuperseded.String()) {
			lastSuccess = max(lastSuccess, r.Version)
		}
	}

	var versions []int
	if len(sources) > 0 {
		versions = slices.Sorted(maps.Keys(heads))
	}

	for _, version := range slices.Backward(versions) {
		if version <= lastSuccess {
			break
		}

		status := heads[version].Labels[storageLabelStatus]

		if status != helmreleasecommon.StatusDeployed.String() && status != helmreleasecommon.StatusFailed.String() {
			continue
		}

		rollbackVersion, err := b.previousHelmRevision(ctx, metadata, version)
		if err != nil {
			return result, fmt.Errorf("find rollback revision preceding revision %d: %w", version, err)
		}

		head := heads[rollbackVersion]
		if head == nil {
			continue
		}

		headStatus := head.Labels[storageLabelStatus]
		superseded := headStatus == helmreleasecommon.StatusSuperseded.String() && status == helmreleasecommon.StatusFailed.String()
		pending := headStatus == helmreleasecommon.StatusPendingRollback.String() &&
			(status == helmreleasecommon.StatusDeployed.String() || status == helmreleasecommon.StatusFailed.String())

		if !superseded && !pending {
			continue
		}

		sourceVersion, err := b.previousHelmRevision(ctx, metadata, rollbackVersion)
		if err != nil {
			return result, fmt.Errorf("find source of Helm rollback revision %d: %w", rollbackVersion, err)
		}

		source := sources[sourceVersion]
		if source == nil {
			continue
		}

		diagnostic, err := readHelmHeadDiagnostic(ctx, b, head)
		if err != nil {
			return result, fmt.Errorf("inspect rollback revision %d: %w", rollbackVersion, err)
		}

		if diagnostic.MultipartManifest {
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

			if target < 1 || target >= sourceVersion {
				continue
			}
		}

		if opts.RollbackRevision != sourceVersion {
			return result, fmt.Errorf("release %q has an interrupted Helm rollback followed by revision %d; use Nelm to roll back explicitly to revision %d", name, version, sourceVersion)
		}

		result.recoverySource, err = b.loadRecoverySource(ctx, source)
		if err != nil {
			return result, fmt.Errorf("load multipart rollback source revision %d: %w", sourceVersion, err)
		}

		result.rescueState = source

		break
	}

	return result, b.discardHelmRollbackTail(ctx, metadata, heads, sources, latest, opts.ReadOnly)
}

func (b *kubeStorageBackend) discardHelmRollbackTail(ctx context.Context, metadata *historyMetadata, heads, sources map[int]*storedObject, latest int, readOnly bool) error {
	for {
		head := heads[latest]
		if head == nil || head.Labels[storageLabelStatus] != helmreleasecommon.StatusPendingRollback.String() {
			return nil
		}

		previous, err := b.previousHelmRevision(ctx, metadata, latest)
		if err != nil {
			return fmt.Errorf("find revision preceding interrupted rollback %d: %w", latest, err)
		}

		if sources[previous] == nil {
			diagnostic, err := readHelmHeadDiagnostic(ctx, b, head)
			if err != nil {
				return fmt.Errorf("inspect interrupted rollback revision %d: %w", latest, err)
			}

			if !diagnostic.isCopiedMultipartRollback(metadata.name, head.Namespace, latest) {
				return nil
			}
		}

		if readOnly {
			metadata.entry(latest).hiddenByRecovery = true
		} else {
			if err := b.deleteMultipartObject(ctx, head); err != nil {
				return fmt.Errorf("remove interrupted Helm rollback revision %d: %w", latest, err)
			}

			_, state := metadata.revisionObjects(head.Namespace, latest)
			metadata.deleteRevision(latest)

			if state != nil {
				if err := metadata.recordState(state, nil); err != nil {
					return fmt.Errorf("record state after deleting Helm rollback revision: %w", err)
				}
			}
		}

		log.Default.Warn(ctx, "Ignoring interrupted Helm rollback of release %q at revision %d", metadata.name, latest)
		latest = previous
	}
}

func (d *helmHeadDiagnostic) isCopiedMultipartRollback(name, namespace string, version int) bool {
	if !d.MultipartManifest || d.Info == nil || d.Info.Status != helmreleasecommon.StatusPendingRollback.String() {
		return false
	}

	if d.Name != name || d.Namespace != namespace || d.Version != version || d.Chart == nil || d.Chart.Metadata == nil {
		return false
	}

	origin, err := decodeMultipartOrigin(d.Chart.Metadata.Annotations)

	return err == nil && origin.Attempt == "" && origin.Name == name && origin.Namespace == namespace && origin.Revision < version
}

func readHelmHeadDiagnostic(ctx context.Context, b storageBackend, head *storedObject) (*helmHeadDiagnostic, error) {
	body, err := b.get(ctx, head.Namespace, head.Key)
	if err != nil {
		return nil, fmt.Errorf("inspect Helm head %q: %w", head.Key, err)
	}

	if !sameHistoryObject(body, head) {
		return nil, fmt.Errorf("release head %q changed since the history was read; retry the command", head.Key)
	}

	var diagnostic helmHeadDiagnostic
	if err := decodeReleaseBody(body.Body, &diagnostic); err != nil {
		return nil, fmt.Errorf("inspect Helm head %q: %w", head.Key, err)
	}

	return &diagnostic, nil
}

func (b *kubeStorageBackend) previousHelmRevision(ctx context.Context, metadata *historyMetadata, version int) (int, error) {
	for previous := version - 1; previous > 0; previous-- {
		entry := metadata.entry(previous)
		if entry == nil || multipartPlaceholderAttempt(entry.helmHead) == "" {
			return previous, nil
		}

		if err := b.validateMultipartPlaceholder(ctx, entry.helmHead); err != nil {
			return 0, fmt.Errorf("verify skipped placeholder at revision %d: %w", previous, err)
		}
	}

	return 0, nil
}

func (b *kubeStorageBackend) loadRecoverySource(ctx context.Context, source *storedObject) (helmrel.Accessor, error) {
	obj, state, err := b.readSnapshotState(ctx, source)
	if err != nil {
		return nil, fmt.Errorf("get rollback source state %q: %w", source.Key, err)
	}

	if obj.deleting {
		return nil, deletingRevisionError(Revision{Name: state.Name, Namespace: state.Namespace, Version: state.Revision, Multipart: true})
	}

	data, err := b.loadMultipartData(ctx, obj, state, LoadRevisionOptions{Resources: true, Config: true, Defaults: true, Archive: true})
	if err != nil {
		return nil, fmt.Errorf("read multipart rollback source: %w", err)
	}

	return FullRevisionAccessor(ctx, data)
}
