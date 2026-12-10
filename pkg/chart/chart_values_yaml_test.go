package chart

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLoadValuesYAML(t *testing.T) {
	values, err := LoadValuesYAML(context.Background(), []byte("a: 1\nid: 9007199254740993\n---\na: 2\n"))
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"a": json.Number("2"), "id": json.Number("9007199254740993")}, values)
}

func TestMergeValuesYAML(t *testing.T) {
	overrides := map[string]any{
		"global": map[string]any{"werf": map[string]any{"repo": "registry/app"}},
		"werf":   map[string]any{"env": "on", "image": map[string]any{"app": "registry/app:tag"}},
	}

	tests := []struct {
		name      string
		data      string
		overrides map[string]any
		expected  string
	}{
		{
			name:     "no values.yaml",
			expected: "global:\n  werf:\n    repo: registry/app\nwerf:\n  env: \"on\"\n  image:\n    app: registry/app:tag\n",
		},
		{
			name:     "values.yaml with comments only",
			data:     "# Defaults.\n# replicas: 1",
			expected: "# Defaults.\n# replicas: 1\nglobal:\n  werf:\n    repo: registry/app\nwerf:\n  env: \"on\"\n  image:\n    app: registry/app:tag\n",
		},
		{
			name:     "nested values merged in place with their indentation",
			data:     "# Defaults.\nlist:\n- a\nwerf:\n    # Overridden.\n    env: dev # env\n    image:\n        other: x\nglobal: {domain: example.com} # flow\n",
			expected: "# Defaults.\nlist:\n- a\nwerf:\n    # Overridden.\n    env: \"on\" # env\n    image:\n        other: x\n        app: registry/app:tag\nglobal:\n  domain: example.com\n  werf:\n    repo: registry/app\n",
		},
		{
			name:     "alias replaced with merged values",
			data:     "base: &base\n  image:\n    other: x\nwerf: *base\n",
			expected: "base: &base\n  image:\n    other: x\nwerf:\n  env: \"on\"\n  image:\n    app: registry/app:tag\n    other: x\nglobal:\n  werf:\n    repo: registry/app\n",
		},
		{
			name:     "anchored values rewritten without comments",
			data:     "# Defaults.\nwerf: &werf\n  env: dev\nother: *werf\n",
			expected: "global:\n  werf:\n    repo: registry/app\nother:\n  env: dev\nwerf:\n  env: \"on\"\n  image:\n    app: registry/app:tag\n",
		},
		{
			name:     "flow values rewritten without comments",
			data:     "# Defaults.\n{replicas: 1}\n",
			expected: "global:\n  werf:\n    repo: registry/app\nreplicas: 1\nwerf:\n  env: \"on\"\n  image:\n    app: registry/app:tag\n",
		},
		{
			name:      "nothing changed",
			data:      "# Defaults.\r\nwerf:\r\n\r\n\r\n  env: \"on\"\r\n",
			overrides: map[string]any{"werf": map[string]any{"env": "on"}},
			expected:  "# Defaults.\r\nwerf:\r\n\r\n\r\n  env: \"on\"\r\n",
		},
		{
			name:      "unchanged anchored values kept",
			data:      "# Defaults.\nimages: &images {app: keep}\ncopy: *images\nenv: old\n",
			overrides: map[string]any{"images": map[string]any{"app": "keep"}, "env": "new"},
			expected:  "# Defaults.\nimages: &images {app: keep}\ncopy: *images\nenv: new\n",
		},
		{
			name:      "unchanged values of a later document rewritten as a single document",
			data:      "replicas: 1\n---\nwerf: {env: prod}\n",
			overrides: map[string]any{"werf": map[string]any{"env": "prod"}},
			expected:  "replicas: 1\nwerf:\n  env: prod\n",
		},
		{
			name:     "values appended after document markers rewritten as a single document",
			data:     "---\n---\n",
			expected: "global:\n  werf:\n    repo: registry/app\nwerf:\n  env: \"on\"\n  image:\n    app: registry/app:tag\n",
		},
		{
			name:      "unchanged values without a final newline rewritten",
			data:      "token: |\n  abc",
			overrides: map[string]any{"token": "abc\n"},
			expected:  "token: |\n  abc\n",
		},
		{
			name:      "unchanged values with a trailing document marker rewritten",
			data:      "a: 1\n---\n",
			overrides: map[string]any{"a": 1},
			expected:  "a: 1\n",
		},
		{
			name:     "documents with comments only rewritten as a single document",
			data:     "---\n# Defaults.\n---\n",
			expected: "global:\n  werf:\n    repo: registry/app\nwerf:\n  env: \"on\"\n  image:\n    app: registry/app:tag\n",
		},
		{
			name:     "documents merged and rewritten without comments",
			data:     "# Defaults.\nreplicas: 1\n---\nreplicas: 3\nport: 80\n",
			expected: "global:\n  werf:\n    repo: registry/app\nport: 80\nreplicas: 3\nwerf:\n  env: \"on\"\n  image:\n    app: registry/app:tag\n",
		},
		{
			name:      "value of a number key replaced",
			data:      "# Defaults.\nwerf:\n  image:\n    123: placeholder\n",
			overrides: map[string]any{"werf": map[string]any{"image": map[string]any{"123": "registry/app:tag"}}},
			expected:  "# Defaults.\nwerf:\n  image:\n    123: registry/app:tag\n",
		},
		{
			name:      "big numbers kept when rewritten",
			data:      "{id: 9007199254740993}\n",
			overrides: map[string]any{"werf": map[string]any{"id": int64(9007199254740995)}},
			expected:  "id: 9007199254740993\nwerf:\n  id: 9007199254740995\n",
		},
		{
			name:     "values with an aliased key rewritten without comments",
			data:     "# Defaults.\nname: &name werf\n*name : {env: dev}\n",
			expected: "global:\n  werf:\n    repo: registry/app\nname: werf\nwerf:\n  env: \"on\"\n  image:\n    app: registry/app:tag\n",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result, err := MergeValuesYAML(context.Background(), []byte(tt.data), lo.Ternary(tt.overrides != nil, tt.overrides, overrides))
			require.NoError(t, err)
			assert.Equal(t, tt.expected, string(result))
		})
	}
}

func TestMergeValuesYAML_FailsIfMergedKeysChange(t *testing.T) {
	_, err := MergeValuesYAML(context.Background(), nil, map[string]any{"settings": map[string]any{"<<": map[string]any{"app": "keep"}}})
	require.ErrorContains(t, err, "merged values change when written as YAML")
}

func TestMergeValuesYAML_FailsIfRewrittenValuesChange(t *testing.T) {
	_, err := MergeValuesYAML(context.Background(), []byte(`{"<<": {app: keep}}`+"\n"), map[string]any{"werf": map[string]any{"env": "prod"}})
	require.ErrorContains(t, err, "merged values change when written as YAML")
}
