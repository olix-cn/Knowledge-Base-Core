package repository

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"knowledge-base-core/internal/types"
)

// setupTestDB creates an in-memory SQLite database with tenant table.
func setupTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&types.Tenant{}, &types.TenantMember{}))
	return db
}

func TestDeleteTenant_SoftDeletesMemberships(t *testing.T) {
	db := setupTestDB(t)
	ctx := context.Background()
	repo := NewTenantRepository(db)

	tenant := &types.Tenant{Name: "gone", Status: "active"}
	require.NoError(t, db.Create(tenant).Error)

	member := &types.TenantMember{
		UserID:   "user-1",
		TenantID: tenant.ID,
		Role:     types.TenantRoleOwner,
		Status:   types.TenantMemberStatusActive,
	}
	require.NoError(t, db.Create(member).Error)

	require.NoError(t, repo.DeleteTenant(ctx, tenant.ID))

	var tenantCount int64
	require.NoError(t, db.Model(&types.Tenant{}).Count(&tenantCount).Error)
	assert.Equal(t, int64(0), tenantCount)

	var memberCount int64
	require.NoError(t, db.Model(&types.TenantMember{}).Count(&memberCount).Error)
	assert.Equal(t, int64(0), memberCount)

	// Unscoped: rows still exist but are soft-deleted.
	var rawTenantCount int64
	require.NoError(t, db.Unscoped().Model(&types.Tenant{}).Count(&rawTenantCount).Error)
	assert.Equal(t, int64(1), rawTenantCount)

	var rawMemberCount int64
	require.NoError(t, db.Unscoped().Model(&types.TenantMember{}).Count(&rawMemberCount).Error)
	assert.Equal(t, int64(1), rawMemberCount)
}

func TestUpdateTenantPreservesHistoricalChatConfiguration(t *testing.T) {
	db := setupTestDB(t)
	require.NoError(t, db.Exec("ALTER TABLE tenants ADD COLUMN chat_history_config TEXT").Error)
	tenant := &types.Tenant{ID: 1, Name: "workspace", StorageQuota: 1000, StorageUsed: 42}
	require.NoError(t, db.Create(tenant).Error)
	const legacy = `{"enabled":true,"knowledge_base_id":"old-history"}`
	require.NoError(t, db.Exec("UPDATE tenants SET chat_history_config = ? WHERE id = ?", legacy, tenant.ID).Error)
	repo := NewTenantRepository(db)
	active, err := repo.GetTenantByID(t.Context(), tenant.ID)
	require.NoError(t, err)
	active.Name = "renamed"
	require.NoError(t, repo.UpdateTenant(t.Context(), active))
	got, err := repo.GetTenantByID(t.Context(), tenant.ID)
	require.NoError(t, err)
	require.Equal(t, "renamed", got.Name)
	require.EqualValues(t, 1000, got.StorageQuota)
	require.EqualValues(t, 42, got.StorageUsed)
	var stored string
	require.NoError(t, db.Raw("SELECT chat_history_config FROM tenants WHERE id = ?", tenant.ID).Row().Scan(&stored))
	require.Equal(t, legacy, stored)
}
