package envfile

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestLoadDoesNotReadImplicitDotenvFiles(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("ENV_FILE", "")
	t.Setenv("DB_DRIVER", "")
	require.NoError(t, os.Unsetenv("DB_DRIVER"))
	require.NoError(t, os.WriteFile(".env", []byte("DB_DRIVER=postgres\n"), 0o600))

	require.NoError(t, Load())
	require.Empty(t, os.Getenv("DB_DRIVER"))
}

func TestLoadExplicitFileRespectsProcessEnvironment(t *testing.T) {
	path := filepath.Join(t.TempDir(), "custom.env")
	t.Setenv("ENV_FILE", path)
	t.Setenv("DB_DRIVER", "postgres")
	t.Setenv("DB_NAME", "")
	require.NoError(t, os.Unsetenv("DB_NAME"))
	require.NoError(t, os.WriteFile(path, []byte("DB_DRIVER=sqlite\nDB_NAME=fixture\n"), 0o600))

	require.NoError(t, Load())
	require.Equal(t, "postgres", os.Getenv("DB_DRIVER"))
	require.Equal(t, "fixture", os.Getenv("DB_NAME"))
}

func TestLoadReportsInvalidExplicitFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "custom.env")
	t.Setenv("ENV_FILE", path)
	require.NoError(t, os.WriteFile(path, []byte("DB_DRIVER=\"unterminated\n"), 0o600))

	require.ErrorContains(t, Load(), "load ENV_FILE")
}
