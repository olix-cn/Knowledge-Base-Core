package service_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"knowledge-base-core/internal/application/repository"
	"knowledge-base-core/internal/application/service"
	"knowledge-base-core/internal/types"
)

func TestStorageBackendResolverScopesPathsAndTenant(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&types.StorageBackend{}))
	repo := repository.NewStorageBackendRepository(db)
	backend := &types.StorageBackend{TenantID: 7, Name: "Local A", Provider: "local", Config: types.StorageBackendConfig{}, LegacyAlias: true}
	require.NoError(t, repo.Create(context.Background(), backend))

	resolver := service.NewStorageBackendService(repo, db)
	_, _, err = resolver.ResolveFileService(context.Background(), &types.Tenant{ID: 7}, backend.ID, "local")
	require.Error(t, err, "retired providers must not silently use MinIO")
	_, err = resolver.ResolveBackend(context.Background(), &types.Tenant{ID: 8}, backend.ID, "")
	require.Error(t, err)
}

func TestResolveFileServiceUsesWorkspaceDefaultForStubTenant(t *testing.T) {
	t.Setenv("STORAGE_TYPE", "minio")
	t.Setenv("MINIO_BUCKET_NAME", "workspace")
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&types.Tenant{}, &types.StorageBackend{}))

	tenantRepo := repository.NewTenantRepository(db)
	storageRepo := repository.NewStorageBackendRepository(db)
	tenant, err := service.NewTenantService(tenantRepo, storageRepo, nil).CreateTenant(
		context.Background(), &types.Tenant{Name: "workspace"})
	require.NoError(t, err)
	require.NotNil(t, tenant.DefaultStorageBackendID)

	resolver := service.NewStorageBackendService(storageRepo, db)
	backend, err := resolver.ResolveBackend(context.Background(), &types.Tenant{ID: tenant.ID}, "", "")
	require.NoError(t, err)
	require.NotNil(t, backend)
	assert.Equal(t, "minio", backend.Provider)
	assert.Equal(t, *tenant.DefaultStorageBackendID, backend.ID)
}

func TestResolveFileServiceFallsBackToEnvWhenWorkspaceHasNoBackend(t *testing.T) {
	t.Setenv("STORAGE_TYPE", "minio")
	t.Setenv("MINIO_BUCKET_NAME", "workspace")
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&types.Tenant{}, &types.StorageBackend{}))
	require.NoError(t, db.Create(&types.Tenant{ID: 9, Name: "legacy"}).Error)

	resolver := service.NewStorageBackendService(repository.NewStorageBackendRepository(db), db)
	svc, provider, err := resolver.ResolveFileService(
		context.Background(), &types.Tenant{ID: 9}, "", "")
	require.Error(t, err, "missing credentials must not fall back to disk")
	require.Nil(t, svc)
	require.Equal(t, "minio", provider)
}
