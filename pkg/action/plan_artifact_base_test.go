package action

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/werf/nelm/v2/pkg/plan"
)

// The artifact was written by the code of commit 4e1d43faa with a stored revision of a Nelm release
// and a fresh candidate.
func TestPlanArtifact_BaseReleaseInfosRoundTrip(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join("testdata", "plan-artifact", "v2-base-4e1d43faa.gz")

	base, err := ReadPlanArtifact(ctx, path, "", "")
	require.NoError(t, err)

	var before struct {
		ReleaseInfos []plan.ReleaseInfo `json:"releaseInfos"`
	}
	require.NoError(t, json.Unmarshal([]byte(base.DataRaw), &before))
	require.Len(t, before.ReleaseInfos, 2)

	require.NotNil(t, before.ReleaseInfos[0].Release)
	assert.Equal(t, 2, before.ReleaseInfos[0].Release.Version())
	assert.Nil(t, before.ReleaseInfos[0].Revision.Annotations, "a fresh release has no storage annotations")
	assert.Equal(t, plan.ReleaseTypeUpgrade, before.ReleaseInfos[0].Must)

	require.NotNil(t, before.ReleaseInfos[1].Release)
	assert.Equal(t, 1, before.ReleaseInfos[1].Release.Version())
	assert.Equal(t, map[string]string{"team": "one", "werf.io/release-version": "v1"}, before.ReleaseInfos[1].Revision.Annotations)
	assert.Equal(t, plan.ReleaseTypeSupersede, before.ReleaseInfos[1].Must)

	reserialized, err := json.Marshal(base.Data)
	require.NoError(t, err)

	var after struct {
		ReleaseInfos []plan.ReleaseInfo `json:"releaseInfos"`
	}
	require.NoError(t, json.Unmarshal(reserialized, &after))
	assert.JSONEq(t, mustJSON(t, before.ReleaseInfos), mustJSON(t, after.ReleaseInfos), "release infos are reserialized without differences")

	reencoded := filepath.Join(t.TempDir(), "artifact.gz")
	require.NoError(t, WritePlanArtifact(ctx, base, reencoded, "", ""))

	reread, err := ReadPlanArtifact(ctx, reencoded, "", "")
	require.NoError(t, err)

	var rereadData struct {
		ReleaseInfos []plan.ReleaseInfo `json:"releaseInfos"`
	}
	require.NoError(t, json.Unmarshal([]byte(reread.DataRaw), &rereadData))
	assert.JSONEq(t, mustJSON(t, before.ReleaseInfos), mustJSON(t, rereadData.ReleaseInfos), "the rewritten artifact keeps the release infos")

	written, err := os.ReadFile(reencoded)
	require.NoError(t, err)
	assert.Less(t, len(written), 4096, "the artifact stays small: %d bytes", len(written))
}

func mustJSON(t *testing.T, value any) string {
	t.Helper()

	data, err := json.Marshal(value)
	require.NoError(t, err)

	return string(data)
}
