package release

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"time"

	"github.com/samber/lo"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation"

	helmrelease "github.com/werf/nelm/v2/pkg/helm/pkg/release/v1"
)

type multipartWrite struct {
	object *storedObject
	parts  []*storedObject
	state  *multipartState
}

func (b *kubeStorageBackend) changeMultipartState(ctx context.Context, obj *storedObject, state *multipartState) (*storedObject, error) {
	state.WriteFence = multipartToken()
	obj.Labels = maps.Clone(obj.Labels)
	obj.Labels[storageLabelModifiedAt] = strconv.FormatInt(time.Now().Unix(), 10)

	next, err := multipartStateObject(state, obj)
	if err != nil {
		return nil, err
	}

	if err := b.writeMultipartObject(ctx, next, false); err != nil {
		return nil, err
	}

	return next, nil
}

func (b *kubeStorageBackend) deleteMultipartObject(ctx context.Context, obj *storedObject) error {
	if obj.UID == "" || obj.ResourceVersion == "" {
		return fmt.Errorf("conditional deletion of %q requires UID and resourceVersion", obj.Key)
	}

	uid, rv := types.UID(obj.UID), obj.ResourceVersion
	opts := metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &uid, ResourceVersion: &rv}}

	var err error
	switch b.kind {
	case kubeStorageKindSecret:
		err = b.client.CoreV1().Secrets(obj.Namespace).Delete(ctx, obj.Key, opts)
	case kubeStorageKindConfigMap:
		err = b.client.CoreV1().ConfigMaps(obj.Namespace).Delete(ctx, obj.Key, opts)
	default:
		panic(fmt.Sprintf("unexpected kube storage kind %q", b.kind))
	}

	if apierrors.IsNotFound(err) {
		return nil
	}

	if err == nil || apierrors.IsTimeout(err) || apierrors.IsServerTimeout(err) {
		_, readErr := b.getObjectMetadata(ctx, obj.Namespace, obj.Key)
		if errors.Is(readErr, ErrReleaseNotFound) {
			return nil
		}

		if err == nil {
			if readErr != nil {
				return fmt.Errorf("confirm deletion of storage object %q; remaining data retained: %w", obj.Key, readErr)
			}

			version, err := strconv.Atoi(obj.Labels[storageLabelVersion])
			if err != nil {
				return fmt.Errorf("identify retained object %q: %w", obj.Key, err)
			}

			return fmt.Errorf("%w: storage object %q still exists after deletion; inspect its finalizers", deletingRevisionError(Revision{Name: obj.Labels[storageLabelName], Namespace: obj.Namespace, Version: version}), obj.Key)
		}
	}

	return fmt.Errorf("delete storage object %q; outcome unconfirmed, remaining data retained: %w", obj.Key, err)
}

func (b *kubeStorageBackend) getObjectMetadata(ctx context.Context, namespace, key string) (*storedObject, error) {
	if b.metadataClient == nil {
		return b.get(ctx, namespace, key)
	}

	object, err := b.metadataClient.Resource(b.gvr()).Namespace(namespace).Get(ctx, key, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("get storage object metadata: %w", kubeStorageError(err))
	}

	return &storedObject{
		Namespace:       object.Namespace,
		Key:             object.Name,
		UID:             string(object.UID),
		ResourceVersion: object.ResourceVersion,
		Labels:          object.Labels,
		Annotations:     object.Annotations,
	}, nil
}

func (b *kubeStorageBackend) linkedMultipartState(ctx context.Context, head *storedObject, revision Revision) (*storedObject, *multipartState, error) {
	if head.Labels[multipartStateUIDLabel] == "" {
		return nil, nil, nil
	}

	obj, err := b.get(ctx, revision.Namespace, multipartStateName(revision.Name, revision.Version))
	if errors.Is(err, ErrReleaseNotFound) {
		return nil, nil, nil
	}

	if err != nil {
		return nil, nil, err
	}

	if !linkedMultipartHead(head, obj) {
		return nil, nil, nil
	}

	state, err := decodeMultipartState(obj)
	if err != nil {
		return nil, nil, err
	}

	if state.Deleting {
		return nil, nil, deletingRevisionError(revision)
	}

	return obj, state, nil
}

func (b *kubeStorageBackend) prepareMultipart(rls *helmrelease.Release, ordinary *storedObject, state *multipartState) (*multipartWrite, error) {
	if rls.Name == "" || rls.Namespace == "" || rls.Version <= 0 {
		return nil, errors.New("multipart release requires a name, namespace and positive revision")
	}

	if rls.Namespace != ordinary.Namespace {
		return nil, fmt.Errorf("multipart release namespace %q differs from storage namespace %q", rls.Namespace, ordinary.Namespace)
	}

	for _, key := range []string{multipartRoleLabel, multipartGroupLabel, multipartGenerationLabel, multipartPhaseLabel} {
		if _, found := rls.Labels[key]; found {
			return nil, fmt.Errorf("release label %q conflicts with multipart storage metadata", key)
		}
	}

	groups, err := splitMultipartRelease(rls)
	if err != nil {
		return nil, fmt.Errorf("split release %q revision %d: %w", rls.Name, rls.Version, err)
	}

	if state == nil {
		state = newMultipartState(rls)
	}

	next := *newMultipartState(rls)
	next.Phase, next.Predecessor = multipartPhasePublished, state.Predecessor
	next.Removed = state.Removed
	next.Groups = make(map[string]multipartGroup, len(multipartGroups))

	var parts []*storedObject

	chunkSize := multipartObjectLimit
	if b.multipartBase64 {
		chunkSize = multipartObjectLimit / 4 * 3
	}

	for _, name := range multipartGroups {
		body := groups[name]

		descriptor := multipartGroup{
			Generation:     multipartToken(),
			CompressedSize: len(body),
			SHA256:         fmt.Sprintf("%x", sha256.Sum256(body)),
			PartCount:      (len(body) + chunkSize - 1) / chunkSize,
		}
		if previous, found := state.Groups[name]; found && previous.CompressedSize == descriptor.CompressedSize && previous.SHA256 == descriptor.SHA256 {
			next.Groups[name] = previous
			continue
		}

		next.Groups[name] = descriptor
		for index := 0; index < descriptor.PartCount; index++ {
			chunk := body[index*chunkSize : min((index+1)*chunkSize, len(body))]
			if b.multipartBase64 {
				chunk = []byte(base64.StdEncoding.EncodeToString(chunk))
			}

			part := &storedObject{
				Namespace: ordinary.Namespace,
				Key:       multipartPartName(&next, name, descriptor.Generation, index),
				DataKey:   multipartChunkKey,
				Body:      chunk,
				Binary:    !b.multipartBase64,
				Labels: map[string]string{
					storageLabelOwner:        multipartOwner,
					storageLabelName:         rls.Name,
					storageLabelVersion:      strconv.Itoa(rls.Version),
					multipartRoleLabel:       "part",
					multipartGroupLabel:      name,
					multipartGenerationLabel: descriptor.Generation,
				},
			}
			if err := b.validateMultipartObject(part); err != nil {
				return nil, err
			}

			parts = append(parts, part)
		}
	}

	nextObject, err := multipartStateObject(&next, ordinary)
	if err != nil {
		return nil, err
	}

	if err := b.validateMultipartObject(nextObject); err != nil {
		return nil, err
	}

	stub, err := newMultipartStub(&next, nextObject)
	if err != nil {
		return nil, err
	}

	if err := b.validateMultipartObject(stub); err != nil {
		return nil, err
	}

	return &multipartWrite{object: nextObject, parts: parts, state: &next}, nil
}

func (b *kubeStorageBackend) publishMultipart(ctx context.Context, write *multipartWrite, base *storedObject) error {
	state, nextObject, parts := write.state, write.object, write.parts

	if base == nil {
		preparing := *state
		preparing.Phase, preparing.Groups = multipartPhasePreparing, nil

		reservation, err := multipartStateObject(&preparing, nextObject)
		if err != nil {
			return err
		}

		reservation.kubeMeta, reservation.UID, reservation.ResourceVersion = nil, "", ""
		if err := b.writeMultipartObject(ctx, reservation, true); err != nil {
			return err
		}

		nextObject.Labels = lo.Assign(reservation.kubeMeta.Labels, nextObject.Labels)
		nextObject.Annotations = lo.Assign(reservation.kubeMeta.Annotations, nextObject.Annotations)
		base = reservation
	}

	for _, part := range parts {
		if err := b.writeMultipartObject(ctx, part, true); err != nil {
			return err
		}
	}

	if createdAt, found := base.Labels[storageLabelCreatedAt]; found {
		nextObject.Labels[storageLabelCreatedAt] = createdAt
	}

	nextObject.kubeMeta, nextObject.UID, nextObject.ResourceVersion = base.kubeMeta, base.UID, base.ResourceVersion
	if err := b.writeMultipartObject(ctx, nextObject, false); err != nil {
		return err
	}

	if err := b.syncMultipartStub(ctx, state, nextObject, base); err != nil {
		return fmt.Errorf("multipart release %q revision %d was saved, but its Helm projection is incomplete: %w", state.Name, state.Revision, err)
	}

	return nil
}

func (b *kubeStorageBackend) syncMultipartStub(ctx context.Context, state *multipartState, stateObj, previous *storedObject) error {
	if state.Deleting {
		return deletingRevisionError(Revision{Name: state.Name, Namespace: state.Namespace, Version: state.Revision})
	}

	if state.Phase != multipartPhasePublished {
		return ErrRevisionUnpublished
	}

	stub, err := newMultipartStub(state, stateObj)
	if err != nil {
		return err
	}

	if state.Removed != nil {
		stub.Annotations[multipartProjectionAnnotation] = state.Removed.Token
	}

	head, err := b.get(ctx, stateObj.Namespace, stub.Key)
	if errors.Is(err, ErrReleaseNotFound) {
		return b.writeMultipartObject(ctx, stub, true)
	}

	if err != nil {
		return err
	}

	if !linkedMultipartHead(head, stateObj) && !multipartMatchesPredecessor(head, state.Predecessor) {
		return fmt.Errorf("conflicting real Helm release at %q; preserving both sources", head.Key)
	}

	for k, v := range head.Labels {
		if _, managed := previous.Labels[k]; !managed {
			if _, found := stub.Labels[k]; !found {
				stub.Labels[k] = v
			}
		}
	}

	for k, v := range head.Annotations {
		if _, managed := previous.Annotations[k]; !managed {
			if _, found := stub.Annotations[k]; !found {
				stub.Annotations[k] = v
			}
		}
	}

	if removed := state.Removed; removed != nil {
		if head.Annotations[multipartProjectionAnnotation] != removed.Token {
			for _, key := range removed.Labels {
				if _, present := stateObj.Labels[key]; !present {
					delete(stub.Labels, key)
				}
			}

			for _, key := range removed.Annotations {
				if _, present := stateObj.Annotations[key]; !present {
					delete(stub.Annotations, key)
				}
			}
		}
	}

	if bytes.Equal(head.Body, stub.Body) && reflect.DeepEqual(head.Labels, stub.Labels) && reflect.DeepEqual(head.Annotations, stub.Annotations) {
		return nil
	}

	stub.kubeMeta, stub.UID, stub.ResourceVersion = head.kubeMeta, head.UID, head.ResourceVersion
	if err := b.writeMultipartObject(ctx, stub, false); err != nil {
		return fmt.Errorf("finalize Helm projection for instance %q: %w", head.UID, err)
	}

	return nil
}

func (b *kubeStorageBackend) updateMultipart(ctx context.Context, rls *helmrelease.Release, ordinary, base *storedObject, state *multipartState) error {
	write, err := b.prepareMultipart(rls, ordinary, state)
	if err != nil {
		return err
	}

	return b.publishMultipart(ctx, write, base)
}

func (b *kubeStorageBackend) validateMultipartObject(obj *storedObject) error {
	if len(obj.Body) > multipartObjectLimit {
		return fmt.Errorf("storage object %q contains %d data bytes, exceeding the %d-byte limit", obj.Key, len(obj.Body), multipartObjectLimit)
	}

	if problems := validation.IsDNS1123Subdomain(obj.Key); len(problems) > 0 {
		return fmt.Errorf("invalid storage object name %q: %v", obj.Key, problems)
	}

	return b.validate(obj)
}

func (b *kubeStorageBackend) writeMultipartObject(ctx context.Context, obj *storedObject, creating bool) error {
	if err := b.validateMultipartObject(obj); err != nil {
		return err
	}

	uid, rv := obj.UID, obj.ResourceVersion
	if !creating && (uid == "" || rv == "") {
		return fmt.Errorf("conditional update of %q requires UID and resourceVersion", obj.Key)
	}

	var writeErr error
	if creating {
		writeErr = b.create(ctx, obj)
	} else {
		writeErr = b.update(ctx, obj)
	}

	if writeErr == nil {
		if obj.UID == "" || obj.ResourceVersion == "" || (!creating && obj.UID != uid) {
			return fmt.Errorf("write %q did not confirm its instance", obj.Key)
		}

		return nil
	}

	observed, err := b.get(ctx, obj.Namespace, obj.Key)
	if err == nil && (creating || observed.UID == uid) && bytes.Equal(observed.Body, obj.Body) && reflect.DeepEqual(observed.Labels, obj.Labels) && reflect.DeepEqual(observed.Annotations, obj.Annotations) && observed.UID != "" && observed.ResourceVersion != "" && (creating || observed.ResourceVersion != rv) {
		obj.kubeMeta, obj.UID, obj.ResourceVersion = observed.kubeMeta, observed.UID, observed.ResourceVersion

		return nil
	}

	return fmt.Errorf("write %q has an unconfirmed outcome; data retained: %w", obj.Key, writeErr)
}

func multipartMatchesPredecessor(obj *storedObject, predecessor *multipartPredecessor) bool {
	return predecessor != nil && obj.UID == predecessor.UID && obj.ResourceVersion == predecessor.ResourceVersion && fmt.Sprintf("%x", sha256.Sum256(obj.Body)) == predecessor.SHA256
}

func multipartStateObject(state *multipartState, base *storedObject) (*storedObject, error) {
	body, err := json.Marshal(state)
	if err != nil {
		return nil, fmt.Errorf("encode multipart state: %w", err)
	}

	obj := *base
	obj.Key, obj.DataKey, obj.Body, obj.Binary = multipartStateName(state.Name, state.Revision), multipartStateKey, body, false
	obj.Labels, obj.Annotations = maps.Clone(base.Labels), maps.Clone(base.Annotations)
	delete(obj.Labels, multipartStateUIDLabel)
	obj.Labels[storageLabelOwner] = multipartOwner
	obj.Labels[multipartRoleLabel] = "state"
	obj.Labels[multipartPhaseLabel] = state.phaseLabel()
	obj.Labels[storageLabelStatus] = state.Info.Status.String()

	return &obj, nil
}

func removedStubMetadata(head, previous, next *storedObject, pending *stubMetadataRemoval) *stubMetadataRemoval {
	var removed stubMetadataRemoval
	if pending != nil && head.Annotations[multipartProjectionAnnotation] != pending.Token {
		removed = *pending
	}

	for key := range multipartUserLabels(previous.Labels) {
		if _, found := next.Labels[key]; !found && !slices.Contains(removed.Labels, key) {
			removed.Labels = append(removed.Labels, key)
		}
	}

	for key := range previous.Annotations {
		if _, found := next.Annotations[key]; !found && !slices.Contains(removed.Annotations, key) {
			removed.Annotations = append(removed.Annotations, key)
		}
	}

	if len(removed.Labels)+len(removed.Annotations) == 0 {
		return nil
	}

	removed.Token = multipartToken()

	return &removed
}
