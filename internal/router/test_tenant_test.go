package router

import (
	"context"
	"knowledge-base-core/internal/types"
	"knowledge-base-core/internal/types/interfaces"
	"os"
)

type stubTenantService struct {
	interfaces.TenantService
	get func(ctx context.Context, id uint64) (*types.Tenant, error)
}

func (s *stubTenantService) GetTenantByID(ctx context.Context, id uint64) (*types.Tenant, error) {
	if s.get == nil {
		return nil, os.ErrNotExist
	}
	return s.get(ctx, id)
}
