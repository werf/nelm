package release

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/dustin/go-humanize"
	"github.com/samber/lo"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation"

	helmrelease "github.com/werf/nelm/v2/pkg/helm/pkg/release/v1"
	"github.com/werf/nelm/v2/pkg/log"
)

type multipartWrite struct {
	attempt string
	// object is the validated head that promotion submits.
	object *storedObject
	parts  []*storedObject
	state  *multipartState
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

	return fmt.Errorf("delete storage object %q; outcome unconfirmed, remaining data retained: %w", obj.Key, err)
}

func (b *kubeStorageBackend) getObjectMetadata(ctx context.Context, namespace, key string) (*storedObject, error) {
	object, err := b.metadataClient.Resource(b.gvr()).Namespace(namespace).Get(ctx, key, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("get metadata of storage object %q (namespace: %q): %w", key, namespace, kubeStorageError(err))
	}

	return storedObjectFromKubeMeta(&object.ObjectMeta), nil
}

func (b *kubeStorageBackend) prepareMultipart(rls *helmrelease.Release, ordinary *storedObject) (*multipartWrite, error) {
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

	state := newMultipartState(rls)
	state.Groups = make(map[string]multipartGroup, len(multipartGroups))

	var parts []*storedObject

	for _, name := range multipartGroups {
		body := groups[name]

		state.Groups[name] = multipartGroup{
			CompressedSize: len(body),
			PartCount:      (len(body) + multipartObjectLimit - 1) / multipartObjectLimit,
		}

		index := 0
		for chunk := range slices.Chunk(body, multipartObjectLimit) {
			part := &storedObject{
				Namespace: ordinary.Namespace,
				Key:       multipartPartName(state, name, index),
				DataKey:   multipartChunkKey,
				Body:      chunk,
				Binary:    true,
				Labels: map[string]string{
					storageLabelOwner:   multipartOwner,
					storageLabelName:    rls.Name,
					storageLabelVersion: strconv.Itoa(rls.Version),
					multipartRoleLabel:  "part",
					multipartGroupLabel: name,
				},
			}
			if err := b.validateMultipartObject(part); err != nil {
				return nil, fmt.Errorf("validate part %q: %w", part.Key, err)
			}

			parts = append(parts, part)
			index++
		}
	}

	head, err := newMultipartStub(state, ordinary, "")
	if err != nil {
		return nil, fmt.Errorf("build multipart head: %w", err)
	}

	if err := b.validateMultipartObject(head); err != nil {
		return nil, fmt.Errorf("validate multipart head before publication: %w", err)
	}

	return &multipartWrite{attempt: multipartToken(), object: head, parts: parts, state: state}, nil
}

// publishMultipart writes the parts and then promotes the Helm head with a UID and resourceVersion
// precondition. Without a head it first reserves the revision with a placeholder; otherwise head is
// the ordinary revision being replaced. It never deletes anything: after a failure a delayed head
// update may still reference the parts, so they stay until the same payload is published again.
func (b *kubeStorageBackend) publishMultipart(ctx context.Context, write *multipartWrite, head *storedObject) (*storedObject, error) {
	state := write.state
	next := *write.object
	revision := Metadata{Name: state.Name, Namespace: state.Namespace, Version: state.Revision}

	if head != nil {
		// A creation checks the revision for leftovers itself before it prunes history.
		existing, err := b.multipartMetadata(ctx, state.Namespace, state.Name, state.Revision)
		if err != nil {
			return nil, fmt.Errorf("list existing objects of release %q revision %d before promotion: %w", state.Name, state.Revision, err)
		}

		own, foreign := splitMultipartParts(existing, state.Namespace, state.Name, state.Revision, state.Groups)
		if len(foreign) > 0 {
			return nil, fmt.Errorf("%w: release %q revision %d already has storage object %q that this payload does not describe; preserving it, retry with the payload that wrote it or remove it once no operation on the release is running",
				ErrReleaseExists, state.Name, state.Revision, foreign[0].Key)
		}

		for _, part := range own {
			if part.deleting {
				revision.deletingObject = part.Key

				return nil, deletingRevisionError(revision)
			}
		}
	}

	if head == nil {
		placeholder, err := newMultipartStub(state, write.object, write.attempt)
		if err != nil {
			return nil, fmt.Errorf("build multipart placeholder: %w", err)
		}

		if err := b.writeMultipartObject(ctx, placeholder, true); err != nil {
			return nil, fmt.Errorf("create multipart placeholder: %w", err)
		}

		if multipartPlaceholderAttempt(placeholder) != write.attempt {
			return nil, fmt.Errorf("stored multipart placeholder %q is unrecognizable", placeholder.Key)
		}

		head = placeholder
	}

	if head.deleting {
		revision.deletingObject = head.Key

		return nil, deletingRevisionError(revision)
	}

	if head.Key != next.Key || head.Namespace != next.Namespace {
		return nil, fmt.Errorf("release head %q in namespace %q does not belong to multipart revision %q", head.Key, head.Namespace, next.Key)
	}

	for _, part := range write.parts {
		if err := b.writeMultipartObject(ctx, part, true); err != nil {
			if errors.Is(err, ErrReleaseExists) {
				return nil, fmt.Errorf("existing part %q of release %q revision %d differs from this payload; preserving it, retry with the payload that wrote it: %w", part.Key, state.Name, state.Revision, err)
			}

			return nil, fmt.Errorf("write part %q of release %q revision %d; written parts are kept, retry with the same release payload: %w", part.Key, state.Name, state.Revision, err)
		}
	}

	next.kubeMeta, next.UID, next.ResourceVersion = head.kubeMeta, head.UID, head.ResourceVersion
	if err := b.writeMultipartObject(ctx, &next, false); err != nil {
		return nil, fmt.Errorf("promote head %q of release %q revision %d; its parts are kept because the update may still apply, retry with the same release payload: %w", next.Key, state.Name, state.Revision, err)
	}

	observed, err := decodeMultipartState(&next)
	if err != nil {
		return nil, fmt.Errorf("confirm promoted multipart head: %w", err)
	}

	if observed.Name != state.Name || observed.Namespace != state.Namespace || observed.Revision != state.Revision || !maps.Equal(observed.Groups, state.Groups) {
		return nil, fmt.Errorf("stored multipart head %q differs from prepared data", next.Key)
	}

	write.state = observed

	var size uint64
	for _, part := range write.parts {
		size += uint64(len(part.Body))
	}

	groupParts := lo.Map(multipartGroups, func(name string, _ int) string {
		return fmt.Sprintf("%s: %d", name, observed.Groups[name].PartCount)
	})

	log.FromContext(ctx).Info(ctx, "Stored revision %d of release %q in multipart format: %s in %d parts (%s)", state.Revision, state.Name, humanize.IBytes(size), len(write.parts), strings.Join(groupParts, ", "))

	return &next, nil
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
	if err == nil && !observed.deleting &&
		observed.UID != "" && observed.ResourceVersion != "" &&
		(creating || observed.UID == uid && observed.ResourceVersion != rv) &&
		sameMultipartContent(observed, obj) {
		obj.kubeMeta, obj.UID, obj.ResourceVersion = observed.kubeMeta, observed.UID, observed.ResourceVersion

		return nil
	}

	return fmt.Errorf("write %q has an unconfirmed outcome; data retained: %w", obj.Key, writeErr)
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

func sameMultipartContent(a, b *storedObject) bool {
	return bytes.Equal(a.Body, b.Body) && reflect.DeepEqual(a.Labels, b.Labels) && reflect.DeepEqual(a.Annotations, b.Annotations)
}
