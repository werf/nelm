package lock

import (
	"context"
	"errors"
	"fmt"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/werf/common-go/pkg/locker_with_retry"
	"github.com/werf/lockgate"
	"github.com/werf/lockgate/pkg/distributed_locker"
	"github.com/werf/nelm/v2/pkg/common"
	"github.com/werf/nelm/v2/pkg/kube"
	"github.com/werf/nelm/v2/pkg/log"
	"github.com/werf/nelm/v2/pkg/resource/spec"
)

var ErrReleaseLockLost = errors.New("release lock lease lost")

type LockManager struct {
	LockerWithRetry *locker_with_retry.LockerWithRetry
	Namespace       string
}

func NewLockManager(ctx context.Context, namespace string, createNamespace bool, clientFactory kube.ClientFactorier) (*LockManager, error) {
	locker := distributed_locker.NewKubernetesLocker(
		clientFactory.Dynamic(), schema.GroupVersionResource{
			Group:    "",
			Version:  "v1",
			Resource: "configmaps",
		}, common.LockConfigMapName, namespace,
	)
	cmLocker := NewConfigMapLocker(common.LockConfigMapName, namespace, namespace, locker, clientFactory, ConfigMapLockerOptions{CreateNamespace: createNamespace})
	lockerWithRetry := locker_with_retry.NewLockerWithRetry(cmLocker, locker_with_retry.LockerWithRetryOptions{
		MaxAcquireAttempts: 10,
		CustomLogWarnFunc: func(msg string) {
			log.FromContext(ctx).Warn(ctx, msg)
		},
		CustomLogErrFunc: func(msg string) {
			log.FromContext(ctx).Error(ctx, msg)
		},
	})

	return &LockManager{
		LockerWithRetry: lockerWithRetry,
		Namespace:       namespace,
	}, nil
}

// LockRelease waits for the release lock until ctx is done. If the lease of the acquired lock is
// lost later, cancelOnLostLease is called with ErrReleaseLockLost. The lock must be unlocked even
// then.
func (lockManager *LockManager) LockRelease(ctx context.Context, releaseName string, cancelOnLostLease context.CancelCauseFunc) (lockgate.LockHandle, error) {
	_, handle, err := lockManager.LockerWithRetry.Acquire(ctx, fmt.Sprintf("release/%s", releaseName), lockgate.AcquireOptions{
		OnWaitFunc: defaultLockerOnWait(ctx),
		OnLostLeaseFunc: func(lock lockgate.LockHandle) error {
			cancelOnLostLease(ErrReleaseLockLost)

			return newLostLeaseError(lock)
		},
	})
	if err != nil {
		return lockgate.LockHandle{}, fmt.Errorf("acquire release lock: %w", err)
	}

	return handle, nil
}

func (lockManager *LockManager) Unlock(ctx context.Context, handle lockgate.LockHandle) error {
	// Once its renewals stop, the lease expires after its TTL anyway.
	ctx, cancel := context.WithTimeout(ctx, distributed_locker.DistributedLockLeaseTTLSeconds*time.Second)
	defer cancel()

	if err := lockManager.LockerWithRetry.Release(ctx, handle); err != nil {
		return fmt.Errorf("release release lock: %w", err)
	}

	return nil
}

type ConfigMapLocker struct {
	ConfigMapName, Namespace string
	Locker                   lockgate.Locker

	clientFactory    kube.ClientFactorier
	createNamespace  bool
	releaseNamespace string
}

func NewConfigMapLocker(configMapName, namespace, releaseNamespace string, locker lockgate.Locker, clientFactory kube.ClientFactorier, options ConfigMapLockerOptions) *ConfigMapLocker {
	return &ConfigMapLocker{
		ConfigMapName:    configMapName,
		Locker:           locker,
		clientFactory:    clientFactory,
		createNamespace:  options.CreateNamespace,
		releaseNamespace: releaseNamespace,
		Namespace:        namespace,
	}
}

func (locker *ConfigMapLocker) Acquire(ctx context.Context, lockName string, opts lockgate.AcquireOptions) (bool, lockgate.LockHandle, error) {
	if err := getOrCreateConfigMapWithNamespaceIfNotExists(ctx, locker.clientFactory, locker.Namespace, locker.releaseNamespace, locker.ConfigMapName, locker.createNamespace); err != nil {
		return false, lockgate.LockHandle{}, fmt.Errorf("unable to prepare kubernetes cm/%s in ns/%s: %w", locker.ConfigMapName, locker.Namespace, err)
	}

	acquired, handle, err := locker.Locker.Acquire(ctx, lockName, opts)
	if err != nil {
		return false, lockgate.LockHandle{}, fmt.Errorf("acquire lock: %w", err)
	}

	return acquired, handle, nil
}

func (locker *ConfigMapLocker) Release(ctx context.Context, lock lockgate.LockHandle) error {
	if err := locker.Locker.Release(ctx, lock); err != nil {
		return fmt.Errorf("release lock: %w", err)
	}

	return nil
}

type ConfigMapLockerOptions struct {
	CreateNamespace bool
}

func getOrCreateConfigMapWithNamespaceIfNotExists(ctx context.Context, clientFactory kube.ClientFactorier, namespace, releaseNamespace, configMapName string, createNamespace bool) error {
	unstruct := &unstructured.Unstructured{
		Object: map[string]interface{}{
			"apiVersion": "v1",
			"kind":       "ConfigMap",
			"metadata": map[string]interface{}{
				"name": configMapName,
			},
		},
	}

	resSpec := spec.NewResourceSpec(unstruct, releaseNamespace, spec.ResourceSpecOptions{})

	if _, err := clientFactory.KubeClient().Get(ctx, resSpec.ResourceMeta, kube.KubeClientGetOptions{
		DefaultNamespace: releaseNamespace,
		TryCache:         true,
	}); err != nil {
		if kube.IsNotFoundErr(err) {
			if createNamespace {
				if err := createNamespaceIfNotExists(ctx, clientFactory, namespace, releaseNamespace); err != nil {
					return fmt.Errorf("create namespace if not exists: %w", err)
				}
			}

			if _, err := clientFactory.KubeClient().Create(ctx, resSpec, kube.KubeClientCreateOptions{
				DefaultNamespace: releaseNamespace,
			}); err != nil {
				return fmt.Errorf("create resource: %w", err)
			}

			return nil
		}

		return fmt.Errorf("get resource: %w", err)
	}

	return nil
}

func createNamespaceIfNotExists(ctx context.Context, clientFactory kube.ClientFactorier, namespace, releaseNamespace string) error {
	unstruct := &unstructured.Unstructured{
		Object: map[string]interface{}{
			"apiVersion": "v1",
			"kind":       "Namespace",
			"metadata": map[string]interface{}{
				"name": namespace,
			},
		},
	}

	resSpec := spec.NewResourceSpec(unstruct, releaseNamespace, spec.ResourceSpecOptions{})

	if _, err := clientFactory.KubeClient().Get(ctx, resSpec.ResourceMeta, kube.KubeClientGetOptions{
		DefaultNamespace: releaseNamespace,
		TryCache:         true,
	}); err != nil {
		if kube.IsNotFoundErr(err) {
			if _, err := clientFactory.KubeClient().Create(ctx, resSpec, kube.KubeClientCreateOptions{
				DefaultNamespace: releaseNamespace,
			}); err != nil {
				return fmt.Errorf("create namespace %q: %w", namespace, err)
			}
		}

		return fmt.Errorf("get namespace %q: %w", namespace, err)
	}

	return nil
}

func defaultLockerOnWait(ctx context.Context) func(lockName string, doWait func() error) error {
	return func(lockName string, doWait func() error) error {
		log.FromContext(ctx).Info(ctx, fmt.Sprintf("Waiting for locked %q", lockName))

		return doWait()
	}
}

func newLostLeaseError(lock lockgate.LockHandle) error {
	return fmt.Errorf("locker has lost the lease for lock %q uuid %q. The operation is canceled, because another process may hold the lock.\nPossible reasons:\n- The lease was not renewed within its TTL (for example, because of Kubernetes API errors or a paused process) or the process clocks are out of sync, and another process took the lock.\n- Another client changed or removed the lock in the Kubernetes API", lock.LockName, lock.UUID)
}
