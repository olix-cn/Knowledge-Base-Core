package service

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"knowledge-base-core/internal/application/repository"
	"knowledge-base-core/internal/types"
	"knowledge-base-core/internal/types/interfaces"
)

func TestGlobalResourceBindingSurvivesCredentialAndLocationChanges(t *testing.T) {
	for name, value := range map[string]string{
		"STORAGE_TYPE": "minio", "MINIO_ENDPOINT": "minio.example:9000",
		"MINIO_BUCKET_NAME": "first-bucket", "MINIO_ACCESS_KEY_ID": "first-key", "MINIO_SECRET_ACCESS_KEY": "secret",
	} {
		t.Setenv(name, value)
	}
	_, db := newResourceCatalogForTest(t)
	require.NoError(t, db.AutoMigrate(&types.StorageBackend{}))
	resources := repository.NewResourceRepository(db)
	storage := repository.NewStorageBackendRepository(db)
	newCatalog := func() *resourceCatalog {
		return NewResourceCatalogWithStorage(resources, storage).(*resourceCatalog)
	}
	ctx := context.Background()
	catalog := newCatalog()
	first, err := catalog.RegisterGlobal(ctx, 7,
		"minio://first-bucket/7/exports/a.png", interfaces.ResourceRegistration{})
	require.NoError(t, err)
	resource, err := catalog.ResolveStorageBinding(ctx, first)
	require.NoError(t, err)
	firstID := resource.StorageBackendID
	require.NotEmpty(t, firstID)

	t.Setenv("MINIO_ACCESS_KEY_ID", "rotated-key")
	catalog = newCatalog()
	resource, err = catalog.ResolveStorageBinding(ctx, first)
	require.NoError(t, err)
	require.Equal(t, firstID, resource.StorageBackendID)
	backend, err := storage.GetByID(ctx, 7, firstID)
	require.NoError(t, err)
	require.Equal(t, "rotated-key", backend.Config.AccessKeyID)
	require.False(t, backend.LegacyAlias)
	require.Equal(t, types.StorageBackendSourceEnv, backend.Source)

	t.Setenv("MINIO_BUCKET_NAME", "second-bucket")
	catalog = newCatalog()
	second, err := catalog.RegisterGlobal(ctx, 7,
		"minio://second-bucket/7/exports/b.png", interfaces.ResourceRegistration{})
	require.NoError(t, err)
	resource, err = catalog.ResolveStorageBinding(ctx, second)
	require.NoError(t, err)
	require.NotEqual(t, firstID, resource.StorageBackendID)
	resource, err = catalog.ResolveStorageBinding(ctx, first)
	require.NoError(t, err)
	require.Equal(t, firstID, resource.StorageBackendID)
	backend, err = storage.GetByID(ctx, 7, firstID)
	require.NoError(t, err)
	require.Equal(t, "first-bucket", backend.Config.BucketName)
}

func TestBoundGlobalResourceDoesNotRecreateMissingOrDisabledInstance(t *testing.T) {
	for _, state := range []string{"disabled", "deleted"} {
		t.Run(state, func(t *testing.T) {
			t.Setenv("STORAGE_TYPE", "minio")
			t.Setenv("MINIO_BUCKET_NAME", "workspace")
			_, db := newResourceCatalogForTest(t)
			require.NoError(t, db.AutoMigrate(&types.StorageBackend{}))
			storage := repository.NewStorageBackendRepository(db)
			catalog := NewResourceCatalogWithStorage(repository.NewResourceRepository(db), storage).(*resourceCatalog)
			ctx := context.Background()
			ref, err := catalog.RegisterGlobal(ctx, 7, "minio://workspace/7/exports/a.png", interfaces.ResourceRegistration{})
			require.NoError(t, err)
			resource, err := catalog.Resolve(ctx, ref)
			require.NoError(t, err)
			if state == "disabled" {
				require.NoError(t, db.Model(&types.StorageBackend{}).Where("id = ?", resource.StorageBackendID).
					Update("status", types.StorageBackendStatusDisabled).Error)
			} else {
				require.NoError(t, storage.Delete(ctx, 7, resource.StorageBackendID))
			}
			_, err = catalog.ResolveStorageBinding(ctx, ref)
			require.Error(t, err)
			stored, err := catalog.Resolve(ctx, ref)
			require.NoError(t, err)
			require.Equal(t, resource.StorageBackendID, stored.StorageBackendID)
		})
	}
}

func TestGlobalMinIOWritesIgnoreWorkspacePathPrefix(t *testing.T) {
	t.Setenv("STORAGE_TYPE", "minio")
	t.Setenv("MINIO_BUCKET_NAME", "workspace")
	t.Setenv("MINIO_PATH_PREFIX", "workspace-only")
	_, db := newResourceCatalogForTest(t)
	require.NoError(t, db.AutoMigrate(&types.StorageBackend{}))
	storage := repository.NewStorageBackendRepository(db)
	catalog := NewResourceCatalogWithStorage(repository.NewResourceRepository(db), storage).(*resourceCatalog)
	ctx := context.Background()
	ref, err := catalog.RegisterGlobal(ctx, 7, "minio://workspace/7/a.txt", interfaces.ResourceRegistration{})
	require.NoError(t, err)
	resource, err := catalog.Resolve(ctx, ref)
	require.NoError(t, err)
	backend, err := storage.GetByID(ctx, 7, resource.StorageBackendID)
	require.NoError(t, err)
	require.NotNil(t, backend)
	require.Empty(t, backend.Config.PathPrefix)
	_, err = catalog.RegisterGlobal(ctx, 7, "minio://other/7/a.txt", interfaces.ResourceRegistration{})
	require.Error(t, err)
}

func TestLegacyResourceBindingNeverOverwritesExistingBinding(t *testing.T) {
	catalog, db := newResourceCatalogForTest(t)
	ctx := context.Background()
	ref, err := catalog.Register(ctx, 7, "oss://bucket/7/exports/a.png", interfaces.ResourceRegistration{})
	require.NoError(t, err)
	resource, err := catalog.Resolve(ctx, ref)
	require.NoError(t, err)
	repo := repository.NewResourceRepository(db)
	bound, err := repo.BindStorageBackend(ctx, resource.ID, "actual-instance")
	require.NoError(t, err)
	require.Equal(t, "actual-instance", bound.StorageBackendID)
	bound, err = repo.BindStorageBackend(ctx, resource.ID, "stale-candidate")
	require.NoError(t, err)
	require.Equal(t, "actual-instance", bound.StorageBackendID)
}
