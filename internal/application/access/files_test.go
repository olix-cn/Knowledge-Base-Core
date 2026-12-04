package access

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
	"knowledge-base-core/internal/types"
)

type fileCatalog struct{ resource *types.StoredResource }

func (c fileCatalog) ResolvePath(_ context.Context, ref string) (string, *types.StoredResource, error) {
	if c.resource == nil {
		return ref, nil, nil
	}
	return c.resource.PhysicalPath, c.resource, nil
}

type fileBinding struct {
	allowed bool
	err     error
	kb      string
	tenant  uint64
}

func (b *fileBinding) IsReferencedByKnowledgeBase(_ context.Context, tenant uint64, kb, _ string) (bool, error) {
	b.kb, b.tenant = kb, tenant
	return b.allowed, b.err
}

func TestKBFilesRequireExactGrantAndBinding(t *testing.T) {
	base := callerContext()
	grant := &KBAccess{
		Caller:            types.CallerFromContext(base),
		KnowledgeBase:     &types.KnowledgeBase{ID: "kb", TenantID: 2},
		EffectiveTenantID: 2,
		Permission:        types.OrgRoleViewer,
	}
	ctx := grant.Context(base)
	bindings := &fileBinding{allowed: true}
	const ref = "resource://AbCdEfGhIjKlMnOpQrStUv"
	catalog := fileCatalog{
		&types.StoredResource{TenantID: 2, PhysicalPath: "local://2/exports/a.png", OriginalName: "a.png"},
	}
	file, err := ResolveKBFile(ctx, grant, "kb", ref, catalog, bindings)
	require.NoError(t, err)
	require.Equal(t, uint64(2), file.OwnerTenantID)
	require.Equal(t, "kb", bindings.kb)
	require.Equal(t, uint64(2), bindings.tenant)
	bindings.allowed = false
	_, err = ResolveKBFile(ctx, grant, "kb", ref, catalog, bindings)
	require.ErrorIs(t, err, ErrForbidden, "a same-tenant file still needs an exact KB binding")
	bindings.allowed = true
	_, err = ResolveKBFile(ctx, grant, "another", ref, catalog, bindings)
	require.ErrorIs(t, err, ErrForbidden)
	_, err = ResolveKBFile(ctx, nil, "kb", ref, catalog, bindings)
	require.ErrorIs(t, err, ErrForbidden, "execution tenant alone is not a grant")
	bindings.err = errors.New("database unavailable")
	_, err = ResolveKBFile(ctx, grant, "kb", ref, catalog, bindings)
	require.ErrorIs(t, err, bindings.err)
}
