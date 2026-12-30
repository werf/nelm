package lock

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/werf/lockgate"
	"github.com/werf/nelm/v2/pkg/kube/fake"
)

// hangingLocker releases nothing until the context is done.
type hangingLocker struct {
	lockgate.Locker
}

func (l *hangingLocker) Release(ctx context.Context, _ lockgate.LockHandle) error {
	<-ctx.Done()

	return fmt.Errorf("release hanging lock: %w", ctx.Err())
}

func newTestLockManager(t *testing.T) (*LockManager, *fake.ClientFactory) {
	t.Helper()

	ctx := context.Background()

	clientFactory, err := fake.NewClientFactory(ctx)
	require.NoError(t, err)

	lockManager, err := NewLockManager(ctx, "test-namespace", false, clientFactory)
	require.NoError(t, err)

	return lockManager, clientFactory
}
