package storageurl

import (
	"context"
	"slices"

	"knowledge-base-core/internal/types"
	"knowledge-base-core/internal/types/interfaces"
)

// NewRequestRewriter builds the Rewriter for one API request or response stream.
//
// ModeHandle yields a disabled Rewriter, so the default path resolves nothing
// and costs no access-grant rows. The tenant is taken from ctx because a
// reference may live on a tenant-configured storage backend rather than the
// process-wide default.
//
// No extra authorization gate applies here, unlike the `/files` proxy which
// rejects KB-restricted API keys. That gate exists because `/files` takes an
// arbitrary caller-supplied path it cannot bind to a KB allow-list. Here the
// references come from a response the caller is already authorized to receive,
// so the server — not the client — chooses which resources get a URL.
func NewRequestRewriter(
	ctx context.Context,
	mode Mode,
	defaultSvc interfaces.FileService,
	storageResolver interfaces.StorageBackendResolver,
) *Rewriter {
	if mode != ModePublic {
		return NewRewriter(nil, "API")
	}
	tenant, _ := types.TenantInfoFromContext(ctx)
	var resolvers []interfaces.StorageBackendResolver
	if storageResolver != nil {
		resolvers = append(resolvers, storageResolver)
	}
	resolver := NewFileServiceResolver(tenant, defaultSvc, resolvers...).WithContext(ctx)
	return NewRewriter(resolver, "API")
}

// CopyReferences returns rewritten copies of retrieval results, covering both the
// chunk text and the structured image_info payload.
func (w *Rewriter) CopyReferences(ctx context.Context, refs []*types.SearchResult) []*types.SearchResult {
	if !w.Enabled() || refs == nil {
		return refs
	}
	out := make([]*types.SearchResult, len(refs))
	for i, ref := range refs {
		if ref == nil {
			continue
		}
		rewritten := *ref
		rewritten.Content = w.String(ctx, ref.Content)
		rewritten.MatchedContent = w.String(ctx, ref.MatchedContent)
		rewritten.ImageInfo = w.String(ctx, ref.ImageInfo)
		rewritten.MatchedImages = slices.Clone(ref.MatchedImages)
		for j := range rewritten.MatchedImages {
			rewritten.MatchedImages[j].URL = w.Ref(ctx, ref.MatchedImages[j].URL)
		}
		out[i] = &rewritten
	}
	return out
}
