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

	diagnostic, err := readHelmHeadDiagnostic(ctx, b, head)
	if err != nil {
		return fmt.Errorf("inspect uninstalling revision %d: %w", latest.Version, err)
	}

	if diagnostic.isHelmUninstallingMultipart(head, name, latest.Version) {
		return fmt.Errorf("release %q revision %d uses Nelm multipart storage and was left uninstalling by an interrupted Helm uninstall; its saved metadata was overwritten by Helm, so Nelm cannot manage this release", name, latest.Version)
	}

	return nil
}

// isHelmUninstallingMultipart reports a genuine multipart head that Helm rewrote: Helm drops the
// multipart labels and replaces the guard description.
func (d *helmHeadDiagnostic) isHelmUninstallingMultipart(head *storedObject, name string, version int) bool {
	if !d.MultipartManifest || d.Info == nil || d.Info.Status != helmreleasecommon.StatusUninstalling.String() || d.Chart == nil || d.Chart.Metadata == nil {
		return false
	}

	origin, err := decodeMultipartOrigin(d.Chart.Metadata.Annotations)
	if err != nil || origin.Attempt != "" || origin.Name != name || origin.Namespace != head.Namespace || origin.Revision != version {
		return false
	}

	return head.Labels[multipartRoleLabel] != multipartHeadRole || d.Info.Description != multipartMessage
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
