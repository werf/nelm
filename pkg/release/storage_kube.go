package release

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/samber/lo"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apiValidation "k8s.io/apimachinery/pkg/api/validation"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	metav1validation "k8s.io/apimachinery/pkg/apis/meta/v1/validation"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/selection"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/apimachinery/pkg/util/validation/field"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/metadata"
)

const (
	kubeStorageKindConfigMap kubeStorageKind = "configmap"
	kubeStorageKindSecret    kubeStorageKind = "secret"

	kubeStorageDataKey  = "release"
	kubeStoragePageSize = 500
)

var _ storageBackend = (*kubeStorageBackend)(nil)

type kubeStorageKind string

type kubeStorageBackend struct {
	client         kubernetes.Interface
	kind           kubeStorageKind
	metadataClient metadata.Interface
}

func newKubeStorageBackend(kind kubeStorageKind, client kubernetes.Interface, metadataClient metadata.Interface) *kubeStorageBackend {
	return &kubeStorageBackend{
		client:         client,
		kind:           kind,
		metadataClient: metadataClient,
	}
}

func (b *kubeStorageBackend) create(ctx context.Context, obj *storedObject) error {
	var err error

	switch b.kind {
	case kubeStorageKindSecret:
		var created *corev1.Secret

		created, err = b.client.CoreV1().Secrets(obj.Namespace).Create(ctx, newKubeSecret(obj), metav1.CreateOptions{})
		if err == nil {
			*obj = *storedObjectFromKubeSecret(created)
		}
	case kubeStorageKindConfigMap:
		var created *corev1.ConfigMap

		created, err = b.client.CoreV1().ConfigMaps(obj.Namespace).Create(ctx, newKubeConfigMap(obj), metav1.CreateOptions{})
		if err == nil {
			*obj = *storedObjectFromKubeConfigMap(created)
		}
	default:
		panic(fmt.Sprintf("unexpected kube storage kind %q", b.kind))
	}

	if apierrors.IsAlreadyExists(err) {
		return ErrReleaseExists
	}

	if err != nil {
		return fmt.Errorf("create %s: %w", b.kind, err)
	}

	return nil
}

func (b *kubeStorageBackend) delete(ctx context.Context, namespace, key string) error {
	var err error

	switch b.kind {
	case kubeStorageKindSecret:
		err = b.client.CoreV1().Secrets(namespace).Delete(ctx, key, metav1.DeleteOptions{})
	case kubeStorageKindConfigMap:
		err = b.client.CoreV1().ConfigMaps(namespace).Delete(ctx, key, metav1.DeleteOptions{})
	default:
		panic(fmt.Sprintf("unexpected kube storage kind %q", b.kind))
	}

	if apierrors.IsNotFound(err) {
		return ErrReleaseNotFound
	}

	if err != nil {
		return fmt.Errorf("delete %s: %w", b.kind, err)
	}

	return nil
}

func (b *kubeStorageBackend) get(ctx context.Context, namespace, key string) (*storedObject, error) {
	switch b.kind {
	case kubeStorageKindSecret:
		secret, err := b.client.CoreV1().Secrets(namespace).Get(ctx, key, metav1.GetOptions{})
		if err != nil {
			return nil, kubeStorageError(err)
		}

		return storedObjectFromKubeSecret(secret), nil
	case kubeStorageKindConfigMap:
		configMap, err := b.client.CoreV1().ConfigMaps(namespace).Get(ctx, key, metav1.GetOptions{})
		if err != nil {
			return nil, kubeStorageError(err)
		}

		return storedObjectFromKubeConfigMap(configMap), nil
	default:
		panic(fmt.Sprintf("unexpected kube storage kind %q", b.kind))
	}
}

func (b *kubeStorageBackend) gvr() schema.GroupVersionResource {
	switch b.kind {
	case kubeStorageKindSecret:
		return schema.GroupVersionResource{Version: "v1", Resource: "secrets"}
	case kubeStorageKindConfigMap:
		return schema.GroupVersionResource{Version: "v1", Resource: "configmaps"}
	default:
		panic(fmt.Sprintf("unexpected kube storage kind %q", b.kind))
	}
}

func (b *kubeStorageBackend) listBodies(ctx context.Context, namespace, selector string, fn func(obj *storedObject) error) error {
	opts := metav1.ListOptions{LabelSelector: selector, Limit: kubeStoragePageSize}
	for {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("list %s: %w", b.kind, err)
		}

		var continueToken string

		switch b.kind {
		case kubeStorageKindSecret:
			list, err := b.client.CoreV1().Secrets(namespace).List(ctx, opts)
			if err != nil {
				return fmt.Errorf("list secrets: %w", err)
			}

			for i := range list.Items {
				if err := ctx.Err(); err != nil {
					return fmt.Errorf("list %s: %w", b.kind, err)
				}

				obj := storedObjectFromKubeSecret(&list.Items[i])
				list.Items[i] = corev1.Secret{}

				if err := fn(obj); err != nil {
					return err
				}
			}

			continueToken = list.Continue
		case kubeStorageKindConfigMap:
			list, err := b.client.CoreV1().ConfigMaps(namespace).List(ctx, opts)
			if err != nil {
				return fmt.Errorf("list configmaps: %w", err)
			}

			for i := range list.Items {
				if err := ctx.Err(); err != nil {
					return fmt.Errorf("list %s: %w", b.kind, err)
				}

				obj := storedObjectFromKubeConfigMap(&list.Items[i])
				list.Items[i] = corev1.ConfigMap{}

				if err := fn(obj); err != nil {
					return err
				}
			}

			continueToken = list.Continue
		default:
			panic(fmt.Sprintf("unexpected kube storage kind %q", b.kind))
		}

		if continueToken == "" {
			if err := ctx.Err(); err != nil {
				return fmt.Errorf("list %s: %w", b.kind, err)
			}

			return nil
		}

		opts.Continue = continueToken
	}
}

// listMetadata always keeps annotations, so that a missing annotation of a Kubernetes head means
// it is absent rather than not loaded.
func (b *kubeStorageBackend) listMetadata(ctx context.Context, namespace, releaseName string, _ bool) ([]*storedObject, error) {
	selector, err := kubeStorageSelector(releaseName, nil)
	if err != nil {
		return nil, fmt.Errorf("build release metadata selector: %w", err)
	}

	var objects []*storedObject
	if err := b.listMetadataPages(ctx, namespace, selector, func(obj *storedObject) error {
		objects = append(objects, obj)

		return nil
	}); err != nil {
		return nil, err
	}

	return objects, nil
}

func (b *kubeStorageBackend) listMetadataPages(ctx context.Context, namespace, selector string, fn func(obj *storedObject) error) error {
	opts := metav1.ListOptions{LabelSelector: selector, Limit: kubeStoragePageSize}
	for {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("list %s metadata: %w", b.kind, err)
		}

		list, err := b.metadataClient.Resource(b.gvr()).Namespace(namespace).List(ctx, opts)
		if err != nil {
			return fmt.Errorf("list %s metadata: %w", b.kind, err)
		}

		for _, item := range list.Items {
			if err := ctx.Err(); err != nil {
				return fmt.Errorf("list %s metadata: %w", b.kind, err)
			}

			if err := fn(storedObjectFromKubeMeta(&item.ObjectMeta)); err != nil {
				return fmt.Errorf("process metadata of %s %q: %w", b.kind, item.Name, err)
			}
		}

		if list.Continue == "" {
			if err := ctx.Err(); err != nil {
				return fmt.Errorf("list %s metadata: %w", b.kind, err)
			}

			return nil
		}

		opts.Continue = list.Continue
	}
}

func (b *kubeStorageBackend) listWithBodies(ctx context.Context, namespace, releaseName string, versions []int, fn func(obj *storedObject) error) error {
	selector, err := kubeStorageSelector(releaseName, versions)
	if err != nil {
		return fmt.Errorf("build selector for revision summaries: %w", err)
	}

	return b.listBodies(ctx, namespace, selector, fn)
}

// scanLatestCandidates keeps the annotations of every object, since they classify multipart heads
// and the API server returns them anyway; callers omit them from revisions.
func (b *kubeStorageBackend) scanLatestCandidates(ctx context.Context, namespace string, selector labels.Selector, withBodies, _ bool, fn func(obj *storedObject) error) error {
	if selector == nil {
		selector = labels.Everything()
	}

	requirements, selectable := selector.Requirements()
	if !selectable {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("list %s: %w", b.kind, err)
		}

		return nil
	}

	combined := labels.Set{storageLabelOwner: storageOwner}.AsSelector().Add(requirements...)

	if withBodies {
		return b.listBodies(ctx, namespace, combined.String(), fn)
	}

	return b.listMetadataPages(ctx, namespace, combined.String(), fn)
}

func (b *kubeStorageBackend) update(ctx context.Context, obj *storedObject) error {
	var err error

	switch b.kind {
	case kubeStorageKindSecret:
		var updated *corev1.Secret

		updated, err = b.client.CoreV1().Secrets(obj.Namespace).Update(ctx, newKubeSecret(obj), metav1.UpdateOptions{})
		if err == nil {
			*obj = *storedObjectFromKubeSecret(updated)
		}
	case kubeStorageKindConfigMap:
		var updated *corev1.ConfigMap

		updated, err = b.client.CoreV1().ConfigMaps(obj.Namespace).Update(ctx, newKubeConfigMap(obj), metav1.UpdateOptions{})
		if err == nil {
			*obj = *storedObjectFromKubeConfigMap(updated)
		}
	default:
		panic(fmt.Sprintf("unexpected kube storage kind %q", b.kind))
	}

	return kubeStorageError(err)
}

func (b *kubeStorageBackend) updateLabels(ctx context.Context, namespace, key string, labels map[string]string) error {
	head, err := b.get(ctx, namespace, key)
	if err != nil {
		return fmt.Errorf("get release head %q: %w", key, err)
	}

	revision, valid, err := revisionFromHead(head)
	if err != nil {
		return fmt.Errorf("%w: identify release head %q: %w", ErrReleaseUndecodable, key, err)
	}

	if multipartPlaceholderAttempt(head) != "" {
		return ErrReleaseNotFound
	}

	if !valid || head.Labels[storageLabelOwner] != storageOwner {
		return fmt.Errorf("%w: invalid identity of release head %q", ErrReleaseUndecodable, key)
	}

	if revision.Deleting {
		return deletingRevisionError(revision)
	}

	diagnostic, _, err := b.classifyRevisionHead(ctx, head, revision)
	if err != nil {
		return fmt.Errorf("identify payload of release head %q: %w", key, err)
	}

	if diagnostic.Info == nil || diagnostic.Name != revision.Name || diagnostic.Version != revision.Version ||
		(diagnostic.Namespace != "" && diagnostic.Namespace != namespace) {
		return fmt.Errorf("%w: invalid release head %q", ErrReleaseUndecodable, key)
	}

	if head.ResourceVersion == "" {
		return fmt.Errorf("conditional patch of %q requires resourceVersion", key)
	}

	if errs := metav1validation.ValidateLabels(labels, field.NewPath("metadata", "labels")); len(errs) != 0 {
		kind := lo.Ternary(b.kind == kubeStorageKindSecret, "Secret", "ConfigMap")

		return fmt.Errorf("validate revision labels: %w", apierrors.NewInvalid(schema.GroupKind{Kind: kind}, key, errs))
	}

	meta := map[string]any{"resourceVersion": head.ResourceVersion}
	if len(labels) != 0 {
		meta["labels"] = labels
	}

	patch, err := json.Marshal(map[string]any{"metadata": meta})
	if err != nil {
		return fmt.Errorf("encode release label patch: %w", err)
	}

	_, err = b.metadataClient.Resource(b.gvr()).Namespace(namespace).Patch(ctx, key, types.MergePatchType, patch, metav1.PatchOptions{})

	return kubeStorageError(err)
}

func (b *kubeStorageBackend) validate(obj *storedObject) error {
	if err := metav1validation.ValidateLabels(obj.Labels, field.NewPath("metadata", "labels")).ToAggregate(); err != nil {
		return fmt.Errorf("validate labels: %w", err)
	}

	if err := apiValidation.ValidateAnnotations(obj.Annotations, field.NewPath("metadata", "annotations")).ToAggregate(); err != nil {
		return fmt.Errorf("validate annotations: %w", err)
	}

	return nil
}

func newKubeConfigMap(obj *storedObject) *corev1.ConfigMap {
	result := &corev1.ConfigMap{ObjectMeta: storedObjectMeta(obj)}
	if obj.Binary {
		result.BinaryData = map[string][]byte{storedObjectDataKey(obj): obj.Body}
	} else {
		result.Data = map[string]string{storedObjectDataKey(obj): string(obj.Body)}
	}

	return result
}

func newKubeSecret(obj *storedObject) *corev1.Secret {
	secret := &corev1.Secret{
		ObjectMeta: storedObjectMeta(obj),
		Data:       map[string][]byte{storedObjectDataKey(obj): obj.Body},
	}
	if obj.Labels[storageLabelOwner] != multipartOwner {
		secret.Type = storageObjectType
	}

	return secret
}

func storedObjectFromKubeConfigMap(configMap *corev1.ConfigMap) *storedObject {
	obj := storedObjectFromKubeMeta(&configMap.ObjectMeta)
	for _, key := range []string{kubeStorageDataKey, multipartChunkKey} {
		if value, found := configMap.Data[key]; found {
			obj.DataKey, obj.Body = key, []byte(value)
			break
		}

		if value, found := configMap.BinaryData[key]; found {
			obj.DataKey, obj.Body, obj.Binary = key, value, true
			break
		}
	}

	return obj
}

func storedObjectFromKubeSecret(secret *corev1.Secret) *storedObject {
	obj := storedObjectFromKubeMeta(&secret.ObjectMeta)
	for _, key := range []string{kubeStorageDataKey, multipartChunkKey} {
		if value, found := secret.Data[key]; found {
			obj.DataKey, obj.Body = key, value
			break
		}
	}

	return obj
}

func kubeStorageError(err error) error {
	if apierrors.IsNotFound(err) {
		return ErrReleaseNotFound
	}

	return err
}

func kubeStorageSelector(releaseName string, versions []int) (string, error) {
	set := labels.Set{storageLabelOwner: storageOwner}

	if releaseName != "" {
		if errs := validation.IsValidLabelValue(releaseName); len(errs) != 0 {
			return "", fmt.Errorf("invalid label value %q: %s", releaseName, strings.Join(errs, "; "))
		}

		set[storageLabelName] = releaseName
	}

	selector := set.AsSelector()

	if versions != nil {
		requirement, err := labels.NewRequirement(storageLabelVersion, selection.In, lo.Map(versions, func(version, _ int) string { return strconv.Itoa(version) }))
		if err != nil {
			return "", fmt.Errorf("build version label requirement: %w", err)
		}

		selector = selector.Add(*requirement)
	}

	return selector.String(), nil
}

func storedObjectDataKey(obj *storedObject) string {
	if obj.DataKey != "" {
		return obj.DataKey
	}

	return kubeStorageDataKey
}

func storedObjectFromKubeMeta(meta *metav1.ObjectMeta) *storedObject {
	return &storedObject{
		kubeMeta:        meta,
		Namespace:       meta.Namespace,
		Key:             meta.Name,
		Labels:          meta.Labels,
		Annotations:     meta.Annotations,
		deleting:        meta.DeletionTimestamp != nil,
		UID:             string(meta.UID),
		ResourceVersion: meta.ResourceVersion,
	}
}

func storedObjectMeta(obj *storedObject) metav1.ObjectMeta {
	var meta metav1.ObjectMeta
	if obj.kubeMeta != nil {
		meta = *obj.kubeMeta
	}

	meta.Name, meta.Namespace = obj.Key, obj.Namespace
	meta.Labels, meta.Annotations = obj.Labels, obj.Annotations
	meta.UID, meta.ResourceVersion = types.UID(obj.UID), obj.ResourceVersion

	return meta
}
