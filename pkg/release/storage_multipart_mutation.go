package release

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"sort"
	"strconv"
	"time"

	"k8s.io/apimachinery/pkg/labels"
)

type revisionMetadataUpdate struct {
	annotations map[string]string
	labels      map[string]string
	state       *RevisionState
}

func (s *releaseStorage) UpdateAnnotations(ctx context.Context, revision Revision, annotations map[string]string) error {
	return s.updateRevisionMetadata(ctx, revision, revisionMetadataUpdate{annotations: annotations})
}

func (s *releaseStorage) UpdateRevisionState(ctx context.Context, revision Revision, state RevisionState) error {
	return s.updateRevisionMetadata(ctx, revision, revisionMetadataUpdate{state: &state})
}

func (b *kubeStorageBackend) deleteMultipartRevision(ctx context.Context, obj *storedObject, state *multipartState) error {
	if state.Deleting {
		return fmt.Errorf("%w: interrupted deletion requires checking the remaining storage objects", ErrRevisionDeleting)
	}

	candidates, err := b.multipartDeletionCandidates(ctx, obj.Namespace, state)
	if err != nil {
		return err
	}

	state.Deleting = true

	obj, err = b.changeMultipartState(ctx, obj, state)
	if err != nil {
		return err
	}

	for _, candidate := range candidates {
		if err := b.deleteMultipartObject(ctx, candidate); err != nil {
			return err
		}
	}

	return b.deleteMultipartObject(ctx, obj)
}

func (b *kubeStorageBackend) multipartDeletionCandidates(ctx context.Context, namespace string, state *multipartState) ([]*storedObject, error) {
	objects, err := b.snapshotMultipartParts(ctx, state, namespace)
	if err != nil {
		return nil, err
	}

	head, err := b.get(ctx, namespace, storageKey(state.Name, state.Revision))
	if err != nil && !errors.Is(err, ErrReleaseNotFound) {
		return nil, err
	}

	if err == nil {
		rls, decodeErr := decodeStoredObject(head)
		if decodeErr != nil {
			return nil, decodeErr
		}

		origin, originErr := multipartStubOrigin(rls)
		if originErr != nil {
			return nil, originErr
		}

		if origin.Name != state.Name || origin.Namespace != state.Namespace || origin.Revision != state.Revision {
			if !multipartMatchesPredecessor(head, state.Predecessor) {
				return nil, fmt.Errorf("conflicting Helm head %q; preserving it and multipart data", head.Key)
			}
		}

		objects = append(objects, head)
	}

	sort.Slice(objects, func(i, j int) bool { return objects[i].Key < objects[j].Key })

	return objects, nil
}

func (b *kubeStorageBackend) multipartMetadata(ctx context.Context, namespace, name string) ([]*storedObject, error) {
	selector := labels.Set{storageLabelOwner: multipartOwner, storageLabelName: name}.AsSelector().String()

	var objects []*storedObject

	visit := func(obj *storedObject) error {
		objects = append(objects, obj)

		return nil
	}
	if b.metadataClient != nil {
		if err := b.listMetadataPages(ctx, namespace, selector, visit); err != nil {
			return nil, err
		}
	} else if err := b.listBodies(ctx, namespace, selector, visit); err != nil {
		return nil, err
	}

	return objects, nil
}

func (b *kubeStorageBackend) snapshotMultipartParts(ctx context.Context, state *multipartState, namespace string) ([]*storedObject, error) {
	objects, err := b.multipartMetadata(ctx, namespace, state.Name)
	if err != nil {
		return nil, err
	}

	var parts []*storedObject
	for _, obj := range objects {
		revision, isState, err := multipartObjectRevision(obj)
		if err != nil {
			return nil, err
		}

		if !isState && revision.Version == state.Revision {
			parts = append(parts, obj)
		}
	}

	return parts, nil
}

func (s *releaseStorage) updateRevisionMetadata(ctx context.Context, revision Revision, update revisionMetadataUpdate) error {
	if revision.Name == "" || revision.Namespace == "" || revision.Version <= 0 {
		return errors.New("release name, namespace and a positive revision are required")
	}

	namespace, err := s.requireNamespace()
	if err != nil {
		return err
	}

	if revision.Namespace != namespace {
		return fmt.Errorf("release namespace %q differs from storage namespace %q", revision.Namespace, namespace)
	}

	if value, found := update.annotations[storageAnnotationReleaseVersion]; found && value != storageAnnotationReleaseVersionV1 {
		return fmt.Errorf("annotation %q is reserved for %q", storageAnnotationReleaseVersion, storageAnnotationReleaseVersionV1)
	}

	if backend, ok := s.backend.(*kubeStorageBackend); ok {
		obj, stored, err := backend.readMultipartState(ctx, revision)
		if err == nil {
			if stored.Deleting {
				return ErrRevisionDeleting
			}

			if stored.Phase != multipartPhasePublished {
				return ErrRevisionUnpublished
			}

			for _, key := range []string{multipartRoleLabel, multipartGroupLabel, multipartGenerationLabel, multipartPhaseLabel} {
				if _, found := update.labels[key]; found {
					return fmt.Errorf("release label %q conflicts with multipart storage metadata", key)
				}
			}

			if update.state != nil {
				stored.Info = *update.state
			}

			if obj.Annotations == nil {
				obj.Annotations = map[string]string{}
			}

			maps.Copy(obj.Annotations, update.annotations)
			maps.Copy(obj.Labels, withoutSystemLabels(update.labels))

			if err := backend.validateMultipartProjection(stored, obj); err != nil {
				return err
			}

			next, err := backend.changeMultipartState(ctx, obj, stored)
			if err != nil {
				return err
			}

			if err := backend.syncMultipartStub(ctx, stored, next); err != nil {
				return fmt.Errorf("release metadata was saved, but its Helm projection is incomplete: %w", err)
			}

			return nil
		}

		if !errors.Is(err, ErrReleaseNotFound) {
			return err
		}
	}

	key := storageKey(revision.Name, revision.Version)
	if update.state == nil && update.annotations == nil {
		if err := s.backend.updateLabels(ctx, namespace, key, withoutSystemLabels(update.labels)); err != nil {
			return fmt.Errorf("update labels of release object %q: %w", key, err)
		}

		return nil
	}

	head, err := s.backend.get(ctx, namespace, key)
	if err != nil {
		return err
	}

	rls, err := decodeStoredObject(head)
	if err != nil {
		return err
	}

	if rls.Manifest == multipartManifest {
		origin, err := multipartStubOrigin(rls)
		if err != nil {
			return err
		}

		if origin.Name != revision.Name || origin.Namespace != namespace || origin.Revision != revision.Version {
			return fmt.Errorf("%w: revision %d of release %q is a copied Helm multipart stub", ErrRevisionUnpublished, revision.Version, revision.Name)
		}

		return fmt.Errorf("%w: multipart state for release %q revision %d is unavailable", ErrReleaseUndecodable, revision.Name, revision.Version)
	}

	if update.state != nil {
		state := update.state
		rls.Info.Status, rls.Info.FirstDeployed, rls.Info.LastDeployed, rls.Info.Deleted, rls.Info.Description = state.Status, state.FirstDeployed, state.LastDeployed, state.Deleted, state.Description
	}

	next := *head

	next.Labels, next.Annotations = maps.Clone(head.Labels), maps.Clone(head.Annotations)
	if next.Labels == nil {
		next.Labels = map[string]string{}
	}

	if next.Annotations == nil {
		next.Annotations = map[string]string{}
	}

	if rls.Info.Annotations == nil {
		rls.Info.Annotations = map[string]string{}
	}

	maps.Copy(next.Annotations, update.annotations)
	maps.Copy(rls.Info.Annotations, update.annotations)
	next.Labels[storageLabelStatus] = rls.Info.Status.String()
	next.Labels[storageLabelModifiedAt] = strconv.FormatInt(time.Now().Unix(), 10)

	next.Body, err = encodeRelease(rls)
	if err != nil {
		return fmt.Errorf("encode release metadata: %w", err)
	}

	return s.updateOrdinaryRelease(ctx, rls, &next, head)
}

func (b *kubeStorageBackend) validateMultipartProjection(state *multipartState, obj *storedObject) error {
	stub, err := newMultipartStub(state, obj)
	if err != nil {
		return err
	}

	return b.validateMultipartObject(stub)
}
