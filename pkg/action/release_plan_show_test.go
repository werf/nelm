package action

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestReleasePlanShow_SecretKey(t *testing.T) {
	const key = "0123456789abcdef0123456789abcdef"

	t.Setenv("WERF_SECRET_KEY", "11111111111111111111111111111111")

	path := filepath.Join(t.TempDir(), "plan.gz")
	require.NoError(t, WritePlanArtifact(context.Background(), &PlanArtifact{APIVersion: PlanArtifactSchemeVersion, Data: &PlanArtifactData{}}, path, key, ""))

	require.NoError(t, ReleasePlanShow(context.Background(), ReleasePlanShowOptions{
		PlanArtifactPath: path,
		SecretKey:        key,
		TempDirPath:      t.TempDir(),
	}))
}
