package release

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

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
		return nil, fmt.Errorf("build updated multipart state: %w", err)
	}

	submitted := next.Body
	if err := b.writeMultipartObject(ctx, next, false); err != nil {
		return nil, fmt.Errorf("write multipart state %q: %w", next.Key, err)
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

	if err == nil || apierrors.IsNotFound(err) {
		return nil
	}

	if apierrors.IsTimeout(err) || apierrors.IsServerTimeout(err) {
		_, readErr := b.getObjectMetadata(ctx, obj.Namespace, obj.Key)
		if errors.Is(readErr, ErrReleaseNotFound) {
			return nil
		}
	}

	return unresolvedHistoryWrite(fmt.Errorf("delete storage object %q; outcome unconfirmed, remaining data retained: %w", obj.Key, err))
}

func (b *kubeStorageBackend) getObjectMetadata(ctx context.Context, namespace, key string) (*storedObject, error) {
	object, err := b.metadataClient.Resource(b.gvr()).Namespace(namespace).Get(ctx, key, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("get metadata of storage object %q (namespace: %q): %w", key, namespace, kubeStorageError(err))
	}

	return storedObjectFromKubeMeta(&object.ObjectMeta), nil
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
		return nil, nil, fmt.Errorf("decode linked state for revision %d: %w", revision.Version, err)
	}

	return obj, state, nil
}

func (b *kubeStorageBackend) prepareMultipart(rls *helmrelease.Release, ordinary *storedObject, predecessor *multipartPredecessor) (*multipartWrite, error) {
	if rls.Name == "" || rls.Namespace == "" || rls.Version <= 0 {
		return nil, errors.New("multipart release requires a name, namespace and positive revision")
	}

	if rls.Namespace != ordinary.Namespace {
		return nil, fmt.Errorf("multipart release namespace %q differs from storage namespace %q", rls.Namespace, ordinary.Namespace)
	}

	if err := validateMultipartUserLabels(rls.Labels); err != nil {
		return nil, fmt.Errorf("validate labels for multipart release: %w", err)
	}

	groups, err := splitMultipartRelease(rls)
	if err != nil {
		return nil, fmt.Errorf("split release %q revision %d: %w", rls.Name, rls.Version, err)
	}

	next := *newMultipartState(rls)
	next.Predecessor = predecessor
	next.Groups = make(map[string]multipartGroup, len(multipartGroups))

	var parts []*storedObject

	for _, name := range multipartGroups {
		body := groups[name]

		descriptor := multipartGroup{
			Generation:     next.WriteFence,
			CompressedSize: len(body),
			SHA256:         fmt.Sprintf("%x", sha256.Sum256(body)),
			PartCount:      (len(body) + multipartObjectLimit - 1) / multipartObjectLimit,
		}

		next.Groups[name] = descriptor

		index := 0
		for chunk := range slices.Chunk(body, multipartObjectLimit) {
			part := &storedObject{
				Namespace: ordinary.Namespace,
				Key:       multipartPartName(&next, name, descriptor.Generation, index),
				DataKey:   multipartChunkKey,
				Body:      chunk,
				Binary:    true,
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
				return nil, fmt.Errorf("validate part %q: %w", part.Key, err)
			}

			parts = append(parts, part)
			index++
		}
	}

	nextObject, err := multipartStateObject(&next, ordinary)
	if err != nil {
		return nil, fmt.Errorf("build multipart state object: %w", err)
	}

	nextObject.Labels[multipartGenerationLabel] = next.WriteFence

	if err := b.validateMultipartObject(nextObject); err != nil {
		return nil, fmt.Errorf("validate multipart state object: %w", err)
	}

	if err := b.validateMultipartProjection(&next, nextObject); err != nil {
		return nil, fmt.Errorf("validate Helm projection before publication: %w", err)
	}

	return &multipartWrite{object: nextObject, parts: parts, state: &next}, nil
}

func (b *kubeStorageBackend) publishMultipart(ctx context.Context, write *multipartWrite, head *storedObject, snapshot *historyMetadata) (*storedObject, error) {
	state, obj := write.state, write.object
	if head == nil {
		placeholder, err := newMultipartStub(state, obj, state.WriteFence)
		if err != nil {
			return nil, fmt.Errorf("build multipart placeholder: %w", err)
		}

		if err := b.writeMultipartObject(ctx, placeholder, true); err != nil {
			return nil, unresolvedHistoryWrite(err)
		}

		if multipartPlaceholderAttempt(placeholder) != state.WriteFence {
			return nil, fmt.Errorf("%w: stored multipart placeholder %q is unrecognizable", errUnconfirmedHistoryMutation, placeholder.Key)
		}

		head = placeholder
	}

	for _, part := range write.parts {
		if err := b.writeMultipartObject(ctx, part, true); err != nil {
			return nil, fmt.Errorf("%w: %w", errUnconfirmedHistoryMutation, err)
		}
	}

	obj.kubeMeta, obj.UID, obj.ResourceVersion = nil, "", ""

	submitted := obj.Body
	if err := b.writeMultipartObject(ctx, obj, true); err != nil {
		return nil, fmt.Errorf("%w: %w", errUnconfirmedHistoryMutation, err)
	}

	if obj.Labels[multipartGenerationLabel] != state.WriteFence {
		return nil, fmt.Errorf("%w: multipart state %q lost its generation", errUnconfirmedHistoryMutation, obj.Key)
	}

	if !bytes.Equal(submitted, obj.Body) {
		observed, err := decodeMultipartState(obj)
		if err != nil {
			return nil, fmt.Errorf("%w: confirm multipart publication: %w", errUnconfirmedHistoryMutation, err)
		}

		if !maps.Equal(observed.Groups, state.Groups) || observed.WriteFence != state.WriteFence {
			return nil, fmt.Errorf("%w: stored multipart index %q differs from prepared data", errUnconfirmedHistoryMutation, obj.Key)
		}

		state = observed
	}

	if snapshot != nil {
		if err := snapshot.recordState(obj, state, true); err != nil {
			return nil, fmt.Errorf("%w: record published multipart state: %w", errUnconfirmedHistoryMutation, err)
		}
	}

	stub, err := b.syncMultipartStub(ctx, state, obj, head)
	if err != nil {
		return nil, fmt.Errorf("%w: finalize multipart release %q revision %d: %w", errUnconfirmedHistoryMutation, state.Name, state.Revision, err)
	}

	return stub, nil
}

func (b *kubeStorageBackend) syncMultipartStub(ctx context.Context, state *multipartState, stateObj, head *storedObject) (*storedObject, error) {
	if stateObj.deleting || head.deleting {
		return nil, deletingRevisionError(Revision{Name: state.Name, Namespace: state.Namespace, Version: state.Revision, Multipart: true})
	}

	isReservation := state.WriteFence != "" && multipartPlaceholderAttempt(head) == state.WriteFence
	if !isReservation && !linkedMultipartHead(head, stateObj) && !multipartMatchesPredecessor(head, state.Predecessor) {
		return nil, fmt.Errorf("conflicting real Helm release at %q; preserving both sources", head.Key)
	}

	stub, err := newMultipartStub(state, stateObj, "")
	if err != nil {
		return nil, fmt.Errorf("build Helm projection for multipart release: %w", err)
	}

	if sameMultipartContent(head, stub) {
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
		return fmt.Errorf("validate multipart object %q before writing: %w", obj.Key, err)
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
		return fmt.Errorf("update multipart object %q: %w", obj.Key, writeErr)
	}

	observed, err := b.get(ctx, obj.Namespace, obj.Key)
	if err == nil &&
		observed.UID != "" && observed.ResourceVersion != "" &&
		(creating || observed.UID == uid && observed.ResourceVersion != rv) &&
		sameMultipartContent(observed, obj) {
		obj.kubeMeta, obj.UID, obj.ResourceVersion = observed.kubeMeta, observed.UID, observed.ResourceVersion

		return nil
	}

	return fmt.Errorf("write %q has an unconfirmed outcome; data retained: %w", obj.Key, writeErr)
}

func sameMultipartContent(a, b *storedObject) bool {
	return bytes.Equal(a.Body, b.Body) && reflect.DeepEqual(a.Labels, b.Labels) && reflect.DeepEqual(a.Annotations, b.Annotations)
}

func multipartMatchesPredecessor(obj *storedObject, predecessor *multipartPredecessor) bool {
	return predecessor != nil && obj.UID != "" && obj.ResourceVersion != "" && obj.UID == predecessor.UID && obj.ResourceVersion == predecessor.ResourceVersion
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
	obj.Labels[storageLabelStatus] = state.Info.Status.String()

	return &obj, nil
}

func multipartPlaceholderAttempt(head *storedObject) string {
	if head == nil || head.Labels[multipartPlaceholderLabel] == "" {
		return ""
	}

	version := head.Labels[storageLabelVersion]
	if head.Labels[storageLabelOwner] != storageOwner || head.Key != "sh.helm.release.v1."+head.Labels[storageLabelName]+".v"+version {
		return ""
	}

	attempt, matches := strings.CutPrefix(head.Labels[multipartPlaceholderLabel], version+".")
	if !matches {
		return ""
	}

	return attempt
}
