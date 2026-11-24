package release

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"sort"

	"k8s.io/apimachinery/pkg/labels"

	helmrelease "github.com/werf/nelm/v2/pkg/helm/pkg/release/v1"
)

func (s *releaseStorage) UpdateAnnotations(ctx context.Context, revision Revision, annotations map[string]string) error {
	if backend, ok := s.backend.(*kubeStorageBackend); ok {
		obj, state, err := backend.readMultipartState(ctx, revision)
		if err == nil {
			if state.Phase != multipartPhasePublished {
				return ErrRevisionUnpublished
			}

			if state.Deleting {
				return ErrRevisionDeleting
			}

			if value, found := annotations[storageAnnotationReleaseVersion]; found && value != storageAnnotationReleaseVersionV1 {
				return fmt.Errorf("annotation %q is reserved for %q", storageAnnotationReleaseVersion, storageAnnotationReleaseVersionV1)
			}

			if obj.Annotations == nil {
				obj.Annotations = map[string]string{}
			}

			maps.Copy(obj.Annotations, annotations)

			if err := backend.validateMultipartProjection(state, obj); err != nil {
				return err
			}

			next, err := backend.changeMultipartState(ctx, obj, state)
			if err != nil {
				return err
			}

			if err := backend.syncMultipartStub(ctx, state, next); err != nil {
				return fmt.Errorf("release annotations were saved, but its Helm projection is incomplete: %w", err)
			}

			return nil
		}

		if err != nil && !errors.Is(err, ErrReleaseNotFound) {
			return err
		}
	}

	rel, err := s.GetRelease(ctx, revision.Name, revision.Version)
	if err != nil {
		return err
	}

	rls := rel.Releaser().(*helmrelease.Release)
	if rls.Info.Annotations == nil {
		rls.Info.Annotations = map[string]string{}
	}

	maps.Copy(rls.Info.Annotations, annotations)

	return s.Update(ctx, rel)
}

func (s *releaseStorage) UpdateRevisionState(ctx context.Context, revision Revision, state RevisionState) error {
	if revision.Name == "" || revision.Namespace == "" || revision.Version <= 0 {
		return errors.New("release name, namespace and a positive revision are required")
	}

	if backend, ok := s.backend.(*kubeStorageBackend); ok {
		obj, stored, err := backend.readMultipartState(ctx, revision)
		if err == nil {
			if stored.Phase != multipartPhasePublished {
				return ErrRevisionUnpublished
			}

			if stored.Deleting {
				return ErrRevisionDeleting
			}

			stored.Info = state

			if err := backend.validateMultipartProjection(stored, obj); err != nil {
				return err
			}

			next, err := backend.changeMultipartState(ctx, obj, stored)
			if err != nil {
				return err
			}

			if err := backend.syncMultipartStub(ctx, stored, next); err != nil {
				return fmt.Errorf("release state was saved, but its Helm projection is incomplete: %w", err)
			}

			return nil
		}

		if err != nil && !errors.Is(err, ErrReleaseNotFound) {
			return err
		}

		if err == nil && stored.Predecessor == nil {
			return ErrRevisionUnpublished
		}
	}

	rel, err := s.GetRelease(ctx, revision.Name, revision.Version)
	if err != nil {
		return err
	}

	rls, err := ReleaserToV1Release(rel.Releaser())
	if err != nil {
		return err
	}

	rls.Info.Status, rls.Info.FirstDeployed, rls.Info.LastDeployed, rls.Info.Deleted, rls.Info.Description = state.Status, state.FirstDeployed, state.LastDeployed, state.Deleted, state.Description

	return s.Update(ctx, rel)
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

func (b *kubeStorageBackend) validateMultipartProjection(state *multipartState, obj *storedObject) error {
	stub, err := newMultipartStub(state, obj)
	if err != nil {
		return err
	}

	return b.validateMultipartObject(stub)
}
