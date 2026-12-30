package lock

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/runtime"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	k8stesting "k8s.io/client-go/testing"

	"github.com/werf/lockgate"
	"github.com/werf/lockgate/pkg/distributed_locker"
)

func TestLockReleaseReportsLeaseLostAfterRenewalsFailPastExpiry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		lockManager, clientFactory := newTestLockManager(t)

		apiDown := &atomic.Bool{}
		clientFactory.Dynamic().(*dynamicfake.FakeDynamicClient).PrependReactor("update", "configmaps", func(k8stesting.Action) (bool, runtime.Object, error) {
			if apiDown.Load() {
				return true, nil, errors.New("api is down")
			}

			return false, nil, nil
		})

		ctx, cancel := context.WithCancelCause(context.Background())
		defer cancel(nil)

		handle, err := lockManager.LockRelease(ctx, "myrelease", cancel)
		require.NoError(t, err)

		apiDown.Store(true)

		start := time.Now()

		<-ctx.Done()

		require.ErrorIs(t, context.Cause(ctx), ErrReleaseLockLost)
		assert.GreaterOrEqual(t, time.Since(start), distributed_locker.DistributedLockLeaseTTLSeconds*time.Second)

		// The callback cancels ctx before the renewal worker returns.
		synctest.Wait()

		apiDown.Store(false)
		require.NoError(t, lockManager.Unlock(context.Background(), handle))
	})
}

func TestLockReleaseStopsWaitingWhenContextIsDone(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := context.Background()
		lockManager, _ := newTestLockManager(t)

		handle, err := lockManager.LockRelease(ctx, "myrelease", func(error) {})
		require.NoError(t, err)

		waitCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()

		start := time.Now()
		_, err = lockManager.LockRelease(waitCtx, "myrelease", func(error) {})

		require.ErrorIs(t, err, context.DeadlineExceeded)
		assert.Equal(t, 5*time.Second, time.Since(start))
		require.NoError(t, lockManager.Unlock(ctx, handle))
	})
}

func TestUnlockGivesUpAfterLeaseTTL(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		lockManager, _ := newTestLockManager(t)
		lockManager.LockerWithRetry.Locker = &hangingLocker{}

		start := time.Now()
		err := lockManager.Unlock(context.Background(), lockgate.LockHandle{})

		require.ErrorIs(t, err, context.DeadlineExceeded)
		assert.Equal(t, distributed_locker.DistributedLockLeaseTTLSeconds*time.Second, time.Since(start))
	})
}

func TestUnlockStopsWhenContextIsDone(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := context.Background()
		lockManager, _ := newTestLockManager(t)

		handle, err := lockManager.LockRelease(ctx, "myrelease", func(error) {})
		require.NoError(t, err)

		canceledCtx, cancel := context.WithCancel(ctx)
		cancel()

		require.ErrorIs(t, lockManager.Unlock(canceledCtx, handle), context.Canceled)
		require.NoError(t, lockManager.Unlock(ctx, handle))
	})
}
