package service

import (
	"testing"

	"github.com/stretchr/testify/require"
	"knowledge-base-core/internal/application/access"
	"knowledge-base-core/internal/types"
	"knowledge-base-core/internal/types/interfaces"
)

func TestCatalogFileAuthorizationRejectsPrivateHandlesInSharedText(t *testing.T) {
	catalog, db := newResourceCatalogForTest(t)
	require.NoError(t, db.AutoMigrate(&types.KnowledgeBase{}, &types.Knowledge{}, &types.Chunk{}, &types.WikiPage{}))
	ctx := newSharedAccessContext()
	const physical = "local://7/exports/private.png"
	ref, err := catalog.Register(ctx, 7, physical, interfaces.ResourceRegistration{})
	require.NoError(t, err)
	for _, kb := range []string{"private", "shared"} {
		require.NoError(t, db.Create(&types.KnowledgeBase{ID: kb, TenantID: 7}).Error)
		require.NoError(
			t,
			db.Create(&types.Knowledge{ID: kb + "-doc", TenantID: 7, KnowledgeBaseID: kb, Type: "file"}).Error,
		)
	}
	require.NoError(
		t,
		catalog.Bind(ctx, ref, types.ResourceOwnerKnowledge, "private-doc", types.ResourceRelationSourceFile),
	)
	text := "![private](" + ref + ") ![legacy](" + physical + ")"
	require.NoError(
		t,
		db.Create(
			&types.Chunk{ID: "chunk", TenantID: 7, KnowledgeBaseID: "shared", KnowledgeID: "shared-doc", Content: text},
		).Error,
	)
	require.NoError(
		t,
		db.Create(&types.WikiPage{ID: "wiki", TenantID: 7, KnowledgeBaseID: "shared", Content: text}).Error,
	)
	grant := &access.KBAccess{
		KnowledgeBase:     &types.KnowledgeBase{ID: "shared", TenantID: 7},
		Caller:            types.CallerFromContext(ctx),
		EffectiveTenantID: 7,
		Permission:        types.OrgRoleViewer,
	}
	lookup := catalog.(interfaces.KBResourceLookup)
	check := func(allowed bool) {
		t.Helper()
		for _, path := range []string{ref, physical} {
			_, err := access.ResolveKBFile(ctx, grant, "shared", path, catalog, lookup)
			if allowed {
				require.NoError(t, err)
			} else {
				require.ErrorIs(t, err, access.ErrForbidden)
			}
		}
	}
	check(false)
	require.NoError(
		t,
		catalog.Bind(ctx, ref, types.ResourceOwnerKnowledge, "shared-doc", types.ResourceRelationSourceFile),
	)
	check(true)
	require.NoError(t, db.Where("id = ?", "shared").Delete(&types.KnowledgeBase{}).Error)
	check(false)
}
