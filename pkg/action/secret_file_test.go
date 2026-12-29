package action

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSecretFileEditAndDecrypt_SecretKey(t *testing.T) {
	const key = "0123456789abcdef0123456789abcdef"

	t.Setenv("WERF_SECRET_KEY", "11111111111111111111111111111111")

	dir := t.TempDir()
	plainPath := filepath.Join(dir, "plain")
	editedPath := filepath.Join(dir, "edited")
	encryptedPath := filepath.Join(dir, "encrypted")
	decryptedPath := filepath.Join(dir, "decrypted")

	require.NoError(t, os.WriteFile(plainPath, []byte("before\n"), 0o600))
	require.NoError(t, os.WriteFile(editedPath, []byte("after\n"), 0o600))

	// The value of EDITOR is split on spaces, which the path of a temporary directory may have.
	t.Chdir(dir)
	t.Setenv("EDITOR", "cp edited")

	require.NoError(t, SecretFileEncrypt(context.Background(), plainPath, SecretFileEncryptOptions{
		OutputFilePath: encryptedPath,
		SecretKey:      key,
		TempDirPath:    t.TempDir(),
	}))
	require.NoError(t, SecretFileEdit(context.Background(), encryptedPath, SecretFileEditOptions{
		SecretKey:   key,
		TempDirPath: t.TempDir(),
	}))
	require.NoError(t, SecretFileDecrypt(context.Background(), encryptedPath, SecretFileDecryptOptions{
		OutputFilePath: decryptedPath,
		SecretKey:      key,
		TempDirPath:    t.TempDir(),
	}))

	decrypted, err := os.ReadFile(decryptedPath)
	require.NoError(t, err)
	assert.Equal(t, "after\n", string(decrypted))
}

func TestSecretValuesFileEditAndDecrypt_SecretKey(t *testing.T) {
	const key = "0123456789abcdef0123456789abcdef"

	t.Setenv("WERF_SECRET_KEY", "11111111111111111111111111111111")

	dir := t.TempDir()
	plainPath := filepath.Join(dir, "values.yaml")
	editedPath := filepath.Join(dir, "edited.yaml")
	encryptedPath := filepath.Join(dir, "secret-values.yaml")
	decryptedPath := filepath.Join(dir, "decrypted.yaml")

	require.NoError(t, os.WriteFile(plainPath, []byte("value: before\n"), 0o600))
	require.NoError(t, os.WriteFile(editedPath, []byte("value: after\n"), 0o600))
	t.Chdir(dir)
	t.Setenv("EDITOR", "cp edited.yaml")

	require.NoError(t, SecretValuesFileEncrypt(context.Background(), plainPath, SecretValuesFileEncryptOptions{
		OutputFilePath: encryptedPath,
		SecretKey:      key,
		TempDirPath:    t.TempDir(),
	}))
	require.NoError(t, SecretValuesFileEdit(context.Background(), encryptedPath, SecretValuesFileEditOptions{
		SecretKey:   key,
		TempDirPath: t.TempDir(),
	}))
	require.NoError(t, SecretValuesFileDecrypt(context.Background(), encryptedPath, SecretValuesFileDecryptOptions{
		OutputFilePath: decryptedPath,
		SecretKey:      key,
		TempDirPath:    t.TempDir(),
	}))

	decrypted, err := os.ReadFile(decryptedPath)
	require.NoError(t, err)
	assert.Equal(t, "value: after\n", string(decrypted))
}
