package release

import (
	"context"
	"fmt"

	helmreleasecommon "github.com/werf/nelm/v2/pkg/helm/pkg/release/common"
)

// handleFailedHelmOperations rejects a multipart release whose latest revision Helm marked as
// uninstalling: Helm rewrote the head, and Nelm keeps no other copy of its metadata.
func (s *ReleaseStorage) handleFailedHelmOperations(ctx context.Context, name string, metadata *historyMetadata) error {
	if err := metadata.require(name); err != nil {
		return fmt.Errorf("check history before checking Helm operations: %w", err)
	}

	b, ok := s.backend.(*kubeStorageBackend)
	if !ok {
		return nil
	}

	revisions := metadata.revisions()
	if len(revisions) == 0 {
		return nil
	}

	latest := revisions[len(revisions)-1]
	if latest.Status != helmreleasecommon.StatusUninstalling.String() {
		return nil
	}

	head := metadata.head(latest.Namespace, latest.Version)
	if head == nil {
		return nil
	}

	body, err := b.get(ctx, head.Namespace, head.Key)
	if err != nil {
		return fmt.Errorf("inspect uninstalling revision %d: %w", latest.Version, err)
	}

	if !sameHistoryObject(body, head) {
		return fmt.Errorf("release head %q changed since the history was read; retry the command", head.Key)
	}

	d, files, err := inspectReleaseHead(body, true)
	if err != nil {
		return fmt.Errorf("inspect uninstalling revision %d: %w", latest.Version, err)
	}

	if !d.MultipartManifest || d.Info == nil || d.Info.Status != helmreleasecommon.StatusUninstalling.String() || d.Chart == nil || d.Chart.Metadata == nil {
		return nil
	}

	file, err := readMultipartReleaseFile(files)
	if err != nil || file.Attempt != "" || file.Name != name || file.Namespace != head.Namespace || file.Revision != latest.Version {
		return nil
	}

	if head.Labels[multipartRoleLabel] != multipartHeadRole || d.Info.Description != multipartMessage {
		return fmt.Errorf("release %q revision %d uses Nelm multipart storage and was left uninstalling by an interrupted Helm uninstall; its saved metadata was overwritten by Helm, so Nelm cannot manage this release", name, latest.Version)
	}

	return nil
}
