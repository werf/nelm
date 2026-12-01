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

	submitted := next.Body
	if err := b.writeMultipartObject(ctx, next, false); err != nil {
		return nil, err
	}

	if !bytes.Equal(submitted, next.Body) {
		confirmed, err := decodeMultipartState(next)
		if err != nil {
			return nil, fmt.Errorf("%w: confirm multipart state: %w", errUnconfirmedHistoryMutation, err)
		}

		*state = *confirmed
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
				return fmt.Errorf("%w: confirm deletion of storage object %q; remaining data retained: %w", errUnconfirmedHistoryMutation, obj.Key, readErr)
			}

			version, err := strconv.Atoi(obj.Labels[storageLabelVersion])
			if err != nil {
				return fmt.Errorf("%w: identify retained object %q: %w", errUnconfirmedHistoryMutation, obj.Key, err)
			}

			revision := Revision{Name: obj.Labels[storageLabelName], Namespace: obj.Namespace, Version: version, deletingObject: obj.Key}

			return fmt.Errorf("%w: %w; inspect its finalizers", errUnconfirmedHistoryMutation, deletingRevisionError(revision))
		}
	}

	return unresolvedHistoryWrite(fmt.Errorf("delete storage object %q; outcome unconfirmed, remaining data retained: %w", obj.Key, err))
}

func (b *kubeStorageBackend) getObjectMetadata(ctx context.Context, namespace, key string) (*storedObject, error) {
	object, err := b.metadataClient.Resource(b.gvr()).Namespace(namespace).Get(ctx, key, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("get storage object metadata: %w", kubeStorageError(err))
	}

	return &storedObject{
		Namespace:       object.Namespace,
		Key:             object.Name,
		deleting:        object.DeletionTimestamp != nil,
		UID:             string(object.UID),
		ResourceVersion: object.ResourceVersion,
		Labels:          object.Labels,
		Annotations:     object.Annotations,
		kubeMeta:        &object.ObjectMeta,
	}, nil
}

func (b *kubeStorageBackend) linkedMultipartState(ctx context.Context, head *storedObject, revision Revision) (*storedObject, *multipartState, error) {
	if head.deleting {
		revision.deletingObject = head.Key

		return nil, nil, deletingRevisionError(revision)
	}

	if head.Labels[multipartStateUIDLabel] == "" {
		return nil, nil, nil
	}

	key := multipartStateName(revision.Name, revision.Version)

	obj, err := b.get(ctx, revision.Namespace, key)
	if errors.Is(err, ErrReleaseNotFound) {
		return nil, nil, nil
	}

	if err != nil {
		return nil, nil, fmt.Errorf("read release %s/%s revision %d state %q: %w", revision.Namespace, revision.Name, revision.Version, key, err)
	}

	if !linkedMultipartHead(head, obj) {
		return nil, nil, nil
	}

	if obj.deleting {
		revision.deletingObject = obj.Key

		return nil, nil, deletingRevisionError(revision)
	}

	state, err := decodeMultipartState(obj)
	if err != nil {
		return nil, nil, err
	}

	if state.Deleting {
		revision.deletingObject = obj.Key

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

func (b *kubeStorageBackend) publishMultipart(ctx context.Context, write *multipartWrite, base *storedObject, creatingRevision bool, snapshot *historyMetadata) (*storedObject, error) {
	state, nextObject, parts := write.state, write.object, write.parts

	if base == nil {
		preparing := *state
		preparing.Phase, preparing.Groups = multipartPhasePreparing, nil

		reservation, err := multipartStateObject(&preparing, nextObject)
		if err != nil {
			return nil, err
		}

		reservation.kubeMeta, reservation.UID, reservation.ResourceVersion = nil, "", ""
		if err := b.writeMultipartObject(ctx, reservation, true); err != nil {
			return nil, unresolvedHistoryWrite(err)
		}

		nextObject.Labels = lo.Assign(reservation.kubeMeta.Labels, nextObject.Labels)
		nextObject.Annotations = lo.Assign(reservation.kubeMeta.Annotations, nextObject.Annotations)

		base = reservation
		if snapshot != nil {
			snapshot.recordState(reservation, nil, true)
		}
	}

	for _, part := range parts {
		if err := b.writeMultipartObject(ctx, part, true); err != nil {
			return nil, fmt.Errorf("%w: %w", errUnconfirmedHistoryMutation, err)
		}
	}

	if createdAt, found := base.Labels[storageLabelCreatedAt]; found {
		nextObject.Labels[storageLabelCreatedAt] = createdAt
	}

	nextObject.kubeMeta, nextObject.UID, nextObject.ResourceVersion = base.kubeMeta, base.UID, base.ResourceVersion

	submitted := nextObject.Body
	if err := b.writeMultipartObject(ctx, nextObject, false); err != nil {
		return nil, fmt.Errorf("%w: %w", errUnconfirmedHistoryMutation, err)
	}

	if !bytes.Equal(submitted, nextObject.Body) {
		confirmed, err := decodeMultipartState(nextObject)
		if err != nil {
			return nil, fmt.Errorf("%w: confirm multipart publication: %w", errUnconfirmedHistoryMutation, err)
		}

		state = confirmed
	}

	if snapshot != nil {
		snapshot.recordState(nextObject, state, true)
	}

	var (
		head *storedObject
		err  error
	)
	if creatingRevision {
		head, err = b.createMultipartStub(ctx, state, nextObject)
	} else {
		head, err = b.syncMultipartStub(ctx, state, nextObject)
	}

	if err != nil {
		return nil, fmt.Errorf("%w: multipart release %q revision %d was saved, but its Helm projection is incomplete: %w", errUnconfirmedHistoryMutation, state.Name, state.Revision, err)
	}

	return head, nil
}

func (b *kubeStorageBackend) createMultipartStub(ctx context.Context, state *multipartState, stateObj *storedObject) (*storedObject, error) {
	stub, err := newMultipartStub(state, stateObj)
	if err != nil {
		return nil, err
	}

	if err := b.writeMultipartObject(ctx, stub, true); err != nil {
		return nil, err
	}

	if !linkedMultipartHead(stub, stateObj) {
		return nil, fmt.Errorf("stored Helm projection %q is not linked to its state", stub.Key)
	}

	return stub, nil
}

func (b *kubeStorageBackend) syncMultipartStub(ctx context.Context, state *multipartState, stateObj *storedObject) (*storedObject, error) {
	return b.syncMultipartStubUsingHead(ctx, state, stateObj, nil)
}

func (b *kubeStorageBackend) syncMultipartStubUsingHead(ctx context.Context, state *multipartState, stateObj, expectedHead *storedObject) (*storedObject, error) {
	if state.Deleting {
		return nil, deletingRevisionError(Revision{Name: state.Name, Namespace: state.Namespace, Version: state.Revision, Multipart: true})
	}

	if state.Phase != multipartPhasePublished {
		return nil, ErrRevisionUnpublished
	}

	stub, err := newMultipartStub(state, stateObj)
	if err != nil {
		return nil, err
	}

	head := expectedHead
	if head == nil {
		head, err = b.get(ctx, stateObj.Namespace, stub.Key)
	}

	if errors.Is(err, ErrReleaseNotFound) {
		if err := b.writeMultipartObject(ctx, stub, true); err != nil {
			return nil, err
		}

		head = stub
		if !linkedMultipartHead(head, stateObj) {
			return nil, fmt.Errorf("stored Helm projection %q is not linked to its state", head.Key)
		}

		return head, nil
	}

	if err != nil {
		return nil, err
	}

	if !linkedMultipartHead(head, stateObj) && !multipartMatchesPredecessor(head, state.Predecessor) {
		return nil, fmt.Errorf("conflicting real Helm release at %q; preserving both sources", head.Key)
	}

	if bytes.Equal(head.Body, stub.Body) && reflect.DeepEqual(head.Labels, stub.Labels) && reflect.DeepEqual(head.Annotations, stub.Annotations) {
		return head, nil
	}

	stub.kubeMeta, stub.UID, stub.ResourceVersion = head.kubeMeta, head.UID, head.ResourceVersion
	if err := b.writeMultipartObject(ctx, stub, false); err != nil {
		return nil, fmt.Errorf("finalize Helm projection for instance %q: %w", head.UID, err)
	}

	if !linkedMultipartHead(stub, stateObj) {
		return nil, fmt.Errorf("stored Helm projection %q is not linked to its state", stub.Key)
	}

	return stub, nil
}

func (b *kubeStorageBackend) updateMultipart(ctx context.Context, rls *helmrelease.Release, ordinary, base *storedObject, state *multipartState) (*storedObject, *storedObject, error) {
	write, err := b.prepareMultipart(rls, ordinary, state)
	if err != nil {
		return nil, nil, err
	}

	head, err := b.publishMultipart(ctx, write, base, false, nil)

	return head, write.object, err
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

	if !creating && apierrors.IsConflict(writeErr) {
		return writeErr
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
