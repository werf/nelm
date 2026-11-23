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

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation"

	helmreleasecommon "github.com/werf/nelm/v2/pkg/helm/pkg/release/common"
	helmrelease "github.com/werf/nelm/v2/pkg/helm/pkg/release/v1"
	"github.com/werf/nelm/v2/pkg/log"
)

func (b *kubeStorageBackend) abortMultipartPreparation(ctx context.Context, obj *storedObject, state *multipartState) (*storedObject, error) {
	state.Phase = multipartPhaseAborted
	state.Info.Status = helmreleasecommon.StatusFailed
	state.Info.Description = "Release preparation interrupted; payload was never published"

	return b.changeMultipartState(ctx, obj, state)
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

	for attempt := 0; attempt < multipartAttempts; attempt++ {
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

		current, readErr := b.getObjectMetadata(ctx, obj.Namespace, obj.Key)
		if errors.Is(readErr, ErrReleaseNotFound) {
			return nil
		}

		if readErr != nil {
			return fmt.Errorf("confirm deletion of %q: %w", obj.Key, readErr)
		}

		if current.UID != obj.UID || current.ResourceVersion != obj.ResourceVersion {
			return fmt.Errorf("storage object %q changed during deletion; replacement preserved", obj.Key)
		}

		if err != nil && !apierrors.IsTimeout(err) && !apierrors.IsServerTimeout(err) {
			return fmt.Errorf("delete %q: %w", obj.Key, err)
		}
	}

	return fmt.Errorf("deletion of %q remains unconfirmed", obj.Key)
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

func (b *kubeStorageBackend) publishMultipart(ctx context.Context, rls *helmrelease.Release, ordinary, base *storedObject, state *multipartState) error {
	if rls.Name == "" || rls.Namespace == "" || rls.Version <= 0 {
		return errors.New("multipart release requires a name, namespace and positive revision")
	}

	if rls.Namespace != ordinary.Namespace {
		return fmt.Errorf("multipart release namespace %q differs from storage namespace %q", rls.Namespace, ordinary.Namespace)
	}

	for _, key := range []string{multipartRoleLabel, multipartGroupLabel, multipartGenerationLabel} {
		if _, found := rls.Labels[key]; found {
			return fmt.Errorf("release label %q conflicts with multipart storage metadata", key)
		}
	}

	groups, err := splitMultipartRelease(rls)
	if err != nil {
		return fmt.Errorf("split release %q revision %d: %w", rls.Name, rls.Version, err)
	}

	creating := base == nil
	if creating && state == nil {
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
				return err
			}

			parts = append(parts, part)
		}
	}

	nextObject, err := multipartStateObject(&next, ordinary)
	if err != nil {
		return err
	}

	if err := b.validateMultipartObject(nextObject); err != nil {
		return err
	}

	stub, err := newMultipartStub(&next, nextObject)
	if err != nil {
		return err
	}

	if err := b.validateMultipartObject(stub); err != nil {
		return err
	}

	headReservation, err := newMultipartHeadReservation(stub)
	if err != nil {
		return err
	}

	if err := b.validateMultipartObject(headReservation); err != nil {
		return err
	}

	if creating {
		reservation, err := multipartStateObject(state, ordinary)
		if err != nil {
			return err
		}

		reservation.UID, reservation.ResourceVersion = "", ""
		if err := b.writeMultipartObject(ctx, reservation, true); err != nil {
			return err
		}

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

	nextObject.UID, nextObject.ResourceVersion = base.UID, base.ResourceVersion
	if err := b.writeMultipartObject(ctx, nextObject, false); err != nil {
		return err
	}

	if err := b.syncMultipartStub(ctx, &next, nextObject); err != nil {
		return fmt.Errorf("multipart release %q revision %d was saved, but its Helm projection is incomplete: %w", rls.Name, rls.Version, err)
	}

	return nil
}

func (b *kubeStorageBackend) readMultipartState(ctx context.Context, revision Revision) (*storedObject, *multipartState, error) {
	obj, err := b.get(ctx, revision.Namespace, multipartStateName(revision.Name, revision.Version))
	if err != nil {
		return nil, nil, err
	}

	state, err := decodeMultipartState(obj)
	if err != nil {
		return nil, nil, err
	}

	return obj, state, nil
}

func (b *kubeStorageBackend) syncMultipartStub(ctx context.Context, state *multipartState, stateObj *storedObject) error {
	if state.Deleting {
		return ErrRevisionDeleting
	}

	if state.Phase != multipartPhasePublished {
		return ErrRevisionUnpublished
	}

	stub, err := newMultipartStub(state, stateObj)
	if err != nil {
		return err
	}

	head, err := b.get(ctx, stateObj.Namespace, stub.Key)
	if errors.Is(err, ErrReleaseNotFound) {
		reservation, err := newMultipartHeadReservation(stub)
		if err != nil {
			return err
		}

		if err := b.writeMultipartObject(ctx, reservation, true); err != nil {
			return fmt.Errorf("reserve Helm head: %w", err)
		}

		head = reservation
	} else if err != nil {
		return err
	}

	release, decodeErr := decodeStoredObject(head)
	if decodeErr == nil {
		origin, err := multipartStubOrigin(release)
		if err != nil {
			return err
		}

		if (origin.Name != state.Name || origin.Namespace != state.Namespace || origin.Revision != state.Revision) && !multipartMatchesPredecessor(head, state.Predecessor) {
			return fmt.Errorf("conflicting real Helm release at %q; preserving both sources", head.Key)
		}
	}

	if bytes.Equal(head.Body, stub.Body) && reflect.DeepEqual(head.Labels, stub.Labels) && reflect.DeepEqual(head.Annotations, stub.Annotations) {
		return nil
	}

	stub.UID, stub.ResourceVersion = head.UID, head.ResourceVersion
	if err := b.writeMultipartObject(ctx, stub, false); err != nil {
		return fmt.Errorf("finalize Helm projection for instance %q: %w", head.UID, err)
	}

	return nil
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

func (b *kubeStorageBackend) warnMultipartHead(ctx context.Context, state *multipartState, obj *storedObject) {
	expected, err := newMultipartStub(state, obj)
	if err != nil {
		log.Default.Warn(ctx, "Release %q revision %d: construct Helm projection: %s", state.Name, state.Revision, err)

		return
	}

	head, err := b.get(ctx, obj.Namespace, expected.Key)
	if err != nil || !bytes.Equal(head.Body, expected.Body) || !reflect.DeepEqual(head.Labels, expected.Labels) || !reflect.DeepEqual(head.Annotations, expected.Annotations) {
		log.Default.Warn(ctx, "Release %q revision %d: Helm head is missing, changed or damaged; using authoritative Nelm multipart state (possible Helm intervention)", state.Name, state.Revision)
	}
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
	for attempt := 0; attempt < multipartAttempts; attempt++ {
		if creating {
			writeErr = b.create(ctx, obj)
		} else {
			writeErr = b.update(ctx, obj)
		}

		if writeErr == nil {
			if obj.UID == "" || obj.ResourceVersion == "" || (!creating && (obj.UID != uid || obj.ResourceVersion == rv)) {
				return fmt.Errorf("write %q did not confirm an instance and a changed resourceVersion", obj.Key)
			}

			return nil
		}

		observed, err := b.get(ctx, obj.Namespace, obj.Key)
		if err == nil && (creating || observed.UID == uid) && bytes.Equal(observed.Body, obj.Body) && reflect.DeepEqual(observed.Labels, obj.Labels) && reflect.DeepEqual(observed.Annotations, obj.Annotations) && observed.UID != "" && observed.ResourceVersion != "" && (creating || observed.ResourceVersion != rv) {
			obj.UID, obj.ResourceVersion = observed.UID, observed.ResourceVersion

			return nil
		}

		if apierrors.IsConflict(writeErr) || errors.Is(writeErr, ErrReleaseExists) || apierrors.IsForbidden(writeErr) || apierrors.IsInvalid(writeErr) {
			break
		}

		if err := ctx.Err(); err != nil {
			break
		}
	}

	return fmt.Errorf("confirm write of %q (outcome may be unknown; data retained): %w", obj.Key, writeErr)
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
	obj.Labels[storageLabelOwner] = multipartOwner
	obj.Labels[multipartRoleLabel] = "state"
	obj.Labels[storageLabelStatus] = state.Info.Status.String()

	return &obj, nil
}
