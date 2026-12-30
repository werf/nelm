package action

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/werf/lockgate"
	"github.com/werf/nelm/v2/pkg/common"
	helmreleasestatus "github.com/werf/nelm/v2/pkg/helm/pkg/release/common"
	"github.com/werf/nelm/v2/pkg/kube"
	"github.com/werf/nelm/v2/pkg/kube/fake"
	"github.com/werf/nelm/v2/pkg/lock"
)

const (
	lockTestReleaseName      = "myrelease"
	lockTestReleaseNamespace = "test-namespace"
)

var lockConfigMapGVR = schema.GroupVersionResource{Version: "v1", Resource: "configmaps"}

func TestReleaseInstall_CanceledDeployUnlocksRelease(t *testing.T) {
	api := newProgressPhasesAPI(t)
	keptManifest := addReleaseConfigMap(t, api, "kept-resource", nil)
	addProgressPhaseRevision(t, api, 1, keptManifest)

	ctx, cancel := context.WithCancel(newStuckRevisionContext(t))
	defer cancel()

	api.onRequest = cancelOnRequest(cancel, http.MethodPatch)

	opts := newStuckRevisionInstallOptions(t, api)
	opts.Chart = newCanceledDeployChart(t, api, keptManifest)
	opts.LegacyNoReleaseLock = false

	_, err := ReleaseInstall(ctx, "progress-release", "progress-ns", opts)
	require.Error(t, err)

	api.state.RTransaction(func(s *progressPhasesAPIState) {
		require.Contains(t, s.configMaps, common.LockConfigMapName)
		assert.Empty(t, s.configMaps[common.LockConfigMapName].Annotations, "the lock must be released")
	})
}

func TestReleaseInstall_LostReleaseLockStopsDeploy(t *testing.T) {
	api := newProgressPhasesAPI(t)
	keptManifest := addReleaseConfigMap(t, api, "kept-resource", nil)
	addProgressPhaseRevision(t, api, 1, keptManifest)

	var takeOverOnce sync.Once

	api.onRequest = func(r *http.Request) {
		if r.Method != http.MethodPatch || r.URL.Query().Get("dryRun") != "" || filepath.Base(r.URL.Path) != "canceled-resource" {
			return
		}

		takeOverOnce.Do(func() {
			// The server notices that the client is gone only once the body is read.
			body, err := io.ReadAll(r.Body)
			if err != nil {
				t.Errorf("read apply body: %s", err)

				return
			}

			r.Body = io.NopCloser(bytes.NewReader(body))

			// A deploy that the lost lock does not cancel gets an answer and goes on.
			takeOverCtx, takeOverCtxCancelFn := context.WithTimeout(r.Context(), 10*time.Second)
			defer takeOverCtxCancelFn()

			takeOverReleaseLock(takeOverCtx, api)
		})
	}

	opts := newStuckRevisionInstallOptions(t, api)
	opts.Chart = newCanceledDeployChart(t, api, keptManifest)
	opts.LegacyNoReleaseLock = false
	opts.AutoRollback = true
	opts.KubeRequestTimeout = 30 * time.Second

	ctx := newStuckRevisionContext(t)

	_, err := ReleaseInstall(ctx, "progress-release", "progress-ns", opts)
	require.ErrorIs(t, err, lock.ErrReleaseLockLost)
	require.NoError(t, ctx.Err(), "the lost lock, not the test deadline, must stop the deploy")
	assert.NotContains(t, err.Error(), "errors occurred", "neither the failure plan nor auto-rollback may be attempted")

	assert.Equal(t, map[int]helmreleasestatus.Status{
		1: helmreleasestatus.StatusDeployed,
		2: helmreleasestatus.StatusPendingUpgrade,
	}, progressPhaseRevisionStatuses(t, newStuckRevisionContext(t), api), "nothing may be written without the lock")
}

func TestReleaseInstall_TimedOutDeployReportsLostReleaseLock(t *testing.T) {
	api := newProgressPhasesAPI(t)
	keptManifest := addReleaseConfigMap(t, api, "kept-resource", nil)
	addProgressPhaseRevision(t, api, 1, keptManifest)

	unblockCtx, unblock := context.WithCancel(context.Background())
	t.Cleanup(unblock)

	api.onRequest = func(r *http.Request) {
		switch {
		// The deploy times out while applying.
		case r.Method == http.MethodPatch && r.URL.Query().Get("dryRun") == "" && filepath.Base(r.URL.Path) == "canceled-resource":
			<-unblockCtx.Done()
		// The failure plan hangs past the grace period, and the lock is lost meanwhile.
		case r.Method == http.MethodPut && filepath.Base(r.URL.Path) == "sh.helm.release.v1.progress-release.v2":
			takeOverReleaseLock(unblockCtx, api)
		}
	}

	opts := newStuckRevisionInstallOptions(t, api)
	opts.Chart = newCanceledDeployChart(t, api, keptManifest)
	opts.LegacyNoReleaseLock = false
	opts.Timeout = 5 * time.Second
	opts.KubeRequestTimeout = time.Minute

	_, err := ReleaseInstall(newStuckRevisionContext(t), "progress-release", "progress-ns", opts)
	require.ErrorContains(t, err, "action timed out after 5s")
	assert.ErrorIs(t, err, lock.ErrReleaseLockLost)
}

// Exercises newReleaseLockManager, the seam all three release actions use to gate locking behind
// LegacyNoReleaseLock: a nil manager means the caller skips acquiring the lock entirely.
func TestReleaseLockAcquiredWhenLegacyNoReleaseLockDisabled(t *testing.T) {
	ctx := context.Background()

	clientFactory, err := fake.NewClientFactory(ctx)
	require.NoError(t, err)

	require.False(t, lockConfigMapExists(t, ctx, clientFactory), "lock ConfigMap must not exist before locking")

	lockManager, lockEnabled, err := newReleaseLockManager(ctx, lockTestReleaseNamespace, clientFactory, false)
	require.NoError(t, err)
	require.True(t, lockEnabled, "locking must be reported enabled")
	require.NotNil(t, lockManager, "lock manager must be constructed when locking is enabled")

	handle, err := lockManager.LockRelease(ctx, lockTestReleaseName, func(error) {})
	require.NoError(t, err)

	assert.True(t, lockConfigMapExists(t, ctx, clientFactory), "acquiring the release lock must create the lock ConfigMap")

	require.NoError(t, lockManager.Unlock(ctx, handle))
}

func TestReleaseLockIsExclusiveWhenLegacyNoReleaseLockDisabled(t *testing.T) {
	ctx := context.Background()

	clientFactory, err := fake.NewClientFactory(ctx)
	require.NoError(t, err)

	lockManager, _, err := newReleaseLockManager(ctx, lockTestReleaseNamespace, clientFactory, false)
	require.NoError(t, err)
	require.NotNil(t, lockManager)

	handle, err := lockManager.LockRelease(ctx, lockTestReleaseName, func(error) {})
	require.NoError(t, err)

	acquired, _, err := lockManager.LockerWithRetry.Acquire(
		ctx,
		"release/"+lockTestReleaseName,
		lockgate.AcquireOptions{NonBlocking: true},
	)
	require.NoError(t, err)
	assert.False(t, acquired, "a held release lock must not be granted twice")

	require.NoError(t, lockManager.Unlock(ctx, handle))

	acquired, secondHandle, err := lockManager.LockerWithRetry.Acquire(
		ctx,
		"release/"+lockTestReleaseName,
		lockgate.AcquireOptions{NonBlocking: true},
	)
	require.NoError(t, err)
	assert.True(t, acquired, "the release lock must be grantable again after unlock")

	require.NoError(t, lockManager.Unlock(ctx, secondHandle))
}

func TestReleaseLockSkippedWhenLegacyNoReleaseLockEnabled(t *testing.T) {
	ctx := context.Background()

	clientFactory, err := fake.NewClientFactory(ctx)
	require.NoError(t, err)

	lockManager, lockEnabled, err := newReleaseLockManager(ctx, lockTestReleaseNamespace, clientFactory, true)
	require.NoError(t, err)
	assert.False(t, lockEnabled, "locking must be reported disabled so callers skip acquiring")
	assert.Nil(t, lockManager, "lock manager must not be constructed when locking is disabled")

	assert.False(t, lockConfigMapExists(t, ctx, clientFactory), "disabling the release lock must not touch the lock ConfigMap")
}

func lockConfigMapExists(t *testing.T, ctx context.Context, clientFactory kube.ClientFactorier) bool {
	t.Helper()

	_, err := clientFactory.Dynamic().
		Resource(lockConfigMapGVR).
		Namespace(lockTestReleaseNamespace).
		Get(ctx, common.LockConfigMapName, metav1.GetOptions{})
	if err != nil {
		require.True(t, apierrors.IsNotFound(err), "unexpected error looking up the lock ConfigMap: %v", err)

		return false
	}

	return true
}
