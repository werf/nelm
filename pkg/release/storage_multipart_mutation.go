package release

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"sort"
	"strconv"
	"strings"

	"k8s.io/apimachinery/pkg/labels"

	helmrelease "github.com/werf/nelm/v2/pkg/helm/pkg/release/v1"
)

type RecoverReleaseOptions struct {
	Deleting bool
}

func (s *releaseStorage) PruneHistory(ctx context.Context, name string) error {
	if s.historyLimit <= 0 {
		return nil
	}

	namespace, err := s.requireNamespace()
	if err != nil {
		return err
	}

	if backend, ok := s.backend.(*kubeStorageBackend); ok {
		if err := backend.preflightMultipartMutation(ctx, namespace, name); err != nil {
			return err
		}
	}

	return s.removeOldestRevisions(ctx, name, s.historyLimit)
}

func (s *releaseStorage) RecoverRelease(ctx context.Context, name string, opts RecoverReleaseOptions) (int, error) {
	namespace, err := s.requireNamespace()
	if err != nil {
		return 0, err
	}

	revisions, err := s.revisions(ctx, name, true)
	if err != nil {
		return 0, err
	}

	maximum := 0
	for _, revision := range revisions {
		maximum = max(maximum, revision.Version)
	}

	backend, ok := s.backend.(*kubeStorageBackend)
	if !ok {
		return maximum, nil
	}

	// Finish the complete scan before permitting cleanup, including interrupted promotions.
	objects, err := backend.multipartMetadata(ctx, namespace, name)
	if err != nil {
		return maximum, err
	}

	if err := backend.preflightMultipartMutation(ctx, namespace, name); err != nil {
		return maximum, err
	}

	for _, obj := range objects {
		revision, isState, err := multipartObjectRevision(obj)
		if err != nil {
			return maximum, err
		}

		maximum = max(maximum, revision.Version)

		if !isState {
			continue
		}

		current, state, err := backend.readMultipartState(ctx, revision)
		if err != nil {
			return maximum, err
		}

		if state.Deleting {
			if err := backend.deleteMultipartRevision(ctx, current, state); err != nil {
				return maximum, err
			}

			continue
		}

		if state.Phase == multipartPhasePreparing && state.Predecessor != nil {
			if err := backend.discardMultipartPromotion(ctx, current, state); err != nil {
				return maximum, err
			}

			continue
		}

		if err := backend.collectMultipartGarbage(ctx, revision); err != nil {
			return maximum, err
		}

		current, state, err = backend.readMultipartState(ctx, revision)
		if err != nil {
			return maximum, err
		}

		if state.Phase == multipartPhasePublished && !opts.Deleting {
			if err := backend.syncMultipartStub(ctx, state, current); err != nil {
				return maximum, err
			}
		}
	}

	return maximum, nil
}

func (s *releaseStorage) UpdateAnnotations(ctx context.Context, revision Revision, annotations map[string]string) error {
	if backend, ok := s.backend.(*kubeStorageBackend); ok {
		obj, state, err := backend.readMultipartState(ctx, revision)
		if err == nil && state.Phase == multipartPhasePublished {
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

	rel, err := s.LoadRevision(ctx, revision)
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
		if err == nil && stored.Phase == multipartPhasePublished {
			if stored.Deleting {
				return ErrRevisionDeleting
			}

			stored.Info = state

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

	rel, err := s.LoadRevision(ctx, revision)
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

func (b *kubeStorageBackend) collectMultipartGarbage(ctx context.Context, revision Revision) error {
	for attempt := 0; attempt < multipartAttempts; attempt++ {
		obj, state, err := b.readMultipartState(ctx, revision)
		if err != nil {
			return err
		}

		candidates, err := b.snapshotMultipartParts(ctx, state, obj.Namespace)
		if err != nil {
			return err
		}

		if len(candidates) == 0 && state.Phase != multipartPhasePreparing {
			return nil
		}

		if state.Phase == multipartPhasePreparing {
			_, err = b.abortMultipartPreparation(ctx, obj, state)
		} else {
			_, err = b.changeMultipartState(ctx, obj, state)
		}

		if err != nil {
			if attempt+1 < multipartAttempts {
				continue
			}

			return err
		}

		used := map[string]bool{}
		for groupName, group := range state.Groups {
			for index := 0; index < group.PartCount; index++ {
				used[multipartPartName(state, groupName, group.Generation, index)] = true
			}
		}

		for _, candidate := range candidates {
			if used[candidate.Key] {
				continue
			}

			if err := b.deleteMultipartObject(ctx, candidate); err != nil {
				return err
			}
		}

		return nil
	}

	return fmt.Errorf("could not fence garbage collection of release %q revision %d", revision.Name, revision.Version)
}

func (b *kubeStorageBackend) deleteMultipartRevision(ctx context.Context, obj *storedObject, state *multipartState) error {
	if !state.Deleting || state.Deletion == nil {
		state.Deleting = true
		state.Deletion = &multipartDeletion{StateUID: obj.UID}

		next, err := b.changeMultipartState(ctx, obj, state)
		if err != nil {
			return err
		}

		obj = next
	}

	for {
		if target := state.Deletion.Target; target != nil {
			next, err := b.deleteMultipartTarget(ctx, obj, state)
			if err != nil {
				return err
			}

			obj = next

			state.Deletion.Cursor, state.Deletion.Target = target.Name, nil

			next, err = b.changeMultipartState(ctx, obj, state)
			if err != nil {
				return err
			}

			obj = next
		}

		candidates, err := b.multipartDeletionCandidates(ctx, obj.Namespace, state)
		if err != nil {
			return err
		}

		if len(candidates) == 0 {
			return b.deleteMultipartObject(ctx, obj)
		}

		for _, candidate := range candidates {
			if candidate.Key <= state.Deletion.Cursor {
				return fmt.Errorf("storage object %q appeared behind the deletion cursor; object and state preserved", candidate.Key)
			}
		}

		for _, candidate := range candidates {
			state.Deletion.Target = &multipartDeleteTarget{
				Name:            candidate.Key,
				UID:             candidate.UID,
				ResourceVersion: candidate.ResourceVersion,
			}

			next, err := b.changeMultipartState(ctx, obj, state)
			if err != nil {
				return err
			}

			obj = next

			next, err = b.deleteMultipartTarget(ctx, obj, state)
			if err != nil {
				return err
			}

			obj = next

			state.Deletion.Cursor, state.Deletion.Target = candidate.Key, nil

			next, err = b.changeMultipartState(ctx, obj, state)
			if err != nil {
				return err
			}

			obj = next
		}
	}
}

func (b *kubeStorageBackend) deleteMultipartTarget(ctx context.Context, obj *storedObject, state *multipartState) (*storedObject, error) {
	for attempt := 0; attempt < multipartAttempts; attempt++ {
		target := state.Deletion.Target
		instance := &storedObject{
			Namespace:       obj.Namespace,
			Key:             target.Name,
			UID:             target.UID,
			ResourceVersion: target.ResourceVersion,
		}

		deleteErr := b.deleteMultipartObject(ctx, instance)
		if deleteErr == nil {
			return obj, nil
		}

		if target.Name != storageKey(state.Name, state.Revision) {
			return nil, deleteErr
		}

		head, err := b.get(ctx, obj.Namespace, target.Name)
		if err != nil {
			return nil, fmt.Errorf("inspect changed deletion target: %w", err)
		}

		if head.UID != target.UID || head.ResourceVersion == target.ResourceVersion {
			return nil, deleteErr
		}

		release, err := decodeRelease(head.Body)
		if err != nil {
			return nil, fmt.Errorf("inspect changed deletion target: %w", err)
		}

		origin, err := multipartStubOrigin(release)
		if err != nil {
			return nil, err
		}

		if release.Info == nil || release.Name != state.Name || release.Namespace != state.Namespace || release.Version != state.Revision || origin.Name != state.Name || origin.Namespace != state.Namespace || origin.Revision != state.Revision {
			return nil, fmt.Errorf("changed deletion target %q is not its own Helm projection; target and state preserved", head.Key)
		}

		// A late projection update can change RV after checkpointing; only the persisted UID may be retried.
		state.Deletion.Target = &multipartDeleteTarget{
			Name:            target.Name,
			UID:             target.UID,
			ResourceVersion: head.ResourceVersion,
		}

		next, err := b.changeMultipartState(ctx, obj, state)
		if err != nil {
			return nil, fmt.Errorf("checkpoint changed Helm projection version: %w", err)
		}

		obj = next
	}

	return nil, fmt.Errorf("release Helm projection kept changing during deletion; target and state preserved")
}

func (b *kubeStorageBackend) discardMultipartPromotion(ctx context.Context, obj *storedObject, state *multipartState) error {
	parts, err := b.snapshotMultipartParts(ctx, state, obj.Namespace)
	if err != nil {
		return err
	}

	state.PromotionCancelled = true

	obj, err = b.changeMultipartState(ctx, obj, state)
	if err != nil {
		return err
	}

	for _, part := range parts {
		if err := b.deleteMultipartObject(ctx, part); err != nil {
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
		if decodeErr == nil {
			origin, originErr := multipartStubOrigin(rls)
			if originErr != nil {
				return nil, originErr
			}

			if origin.Name != state.Name || origin.Namespace != state.Namespace || origin.Revision != state.Revision {
				if !multipartMatchesPredecessor(head, state.Predecessor) {
					return nil, fmt.Errorf("conflicting Helm head %q; preserving it and multipart data", head.Key)
				}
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

func (b *kubeStorageBackend) preflightMultipartMutation(ctx context.Context, namespace, name string) error {
	objects, err := b.logicalRevisionObjects(ctx, namespace, name)
	if err != nil {
		return err
	}

	var reservations []*storedObject
	for _, obj := range objects {
		revision, ok, err := logicalObjectRevision(obj)
		if err != nil {
			return err
		}

		if !ok {
			continue
		}

		if revision.Multipart {
			state, err := decodeMultipartState(obj)
			if err != nil {
				return err
			}

			head, err := b.get(ctx, namespace, storageKey(state.Name, state.Revision))
			if errors.Is(err, ErrReleaseNotFound) {
				continue
			}

			if err != nil {
				return err
			}

			release, err := decodeStoredObject(head)
			if err != nil {
				continue
			}

			origin, err := multipartStubOrigin(release)
			if err != nil {
				return err
			}

			if (origin.Name != state.Name || origin.Namespace != state.Namespace || origin.Revision != state.Revision) && !multipartMatchesPredecessor(head, state.Predecessor) {
				return fmt.Errorf("conflicting real Helm release at %q; preserving both sources", head.Key)
			}

			continue
		}

		if obj.Body == nil {
			obj, err = b.get(ctx, namespace, obj.Key)
			if err != nil {
				return err
			}
		}

		var diagnostic struct {
			Manifest string `json:"manifest"`
		}

		decodeErr := decodeReleaseBody(obj.Body, &diagnostic)
		if diagnostic.Manifest != multipartManifest {
			continue
		}

		if decodeErr != nil {
			return fmt.Errorf("%w: multipart head %q: %w", ErrReleaseUndecodable, obj.Key, decodeErr)
		}

		classified, err := b.classifyMultipartHeadSummary(ctx, obj, revision)
		if err != nil {
			return err
		}

		if classified.DecodeErr != nil {
			return classified.DecodeErr
		}

		if classified.Revision.StoragePhase == "head-reservation" && classified.Revision.PayloadAbsent {
			reservations = append(reservations, obj)
		}
	}

	for _, reservation := range reservations {
		if err := b.deleteMultipartObject(ctx, reservation); err != nil {
			return fmt.Errorf("remove unfinalized Helm head reservation: %w", err)
		}
	}

	return nil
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

func multipartDeletionName(state *multipartState, name string) bool {
	if name == storageKey(state.Name, state.Revision) {
		return true
	}

	prefix := fmt.Sprintf("nelm.release.v1.%s.v%d.", state.Name, state.Revision)

	relative, found := strings.CutPrefix(name, prefix)
	if !found {
		return false
	}

	pieces := strings.Split(relative, ".")
	if len(pieces) != 3 {
		return false
	}

	indexText, found := strings.CutPrefix(pieces[2], "part-")
	if !found {
		return false
	}

	index, err := strconv.Atoi(indexText)
	if err != nil || index < 0 {
		return false
	}

	_, isState, err := multipartObjectRevision(&storedObject{
		Namespace: state.Namespace,
		Key:       name,
		Labels: map[string]string{
			storageLabelOwner:        multipartOwner,
			storageLabelName:         state.Name,
			storageLabelVersion:      strconv.Itoa(state.Revision),
			multipartRoleLabel:       "part",
			multipartGroupLabel:      pieces[0],
			multipartGenerationLabel: pieces[1],
		},
	})

	return err == nil && !isState
}
