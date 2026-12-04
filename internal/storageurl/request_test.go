package storageurl

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"knowledge-base-core/internal/types"
)

func publicRewriter(url string) *Rewriter {
	return NewRewriter(stubResolver(url), "TEST")
}

func TestNewRequestRewriter_HandleModeIsDisabled(t *testing.T) {
	w := NewRequestRewriter(context.Background(), ModeHandle, &stubFileService{}, nil)
	assert.False(t, w.Enabled(), "the default mode must not resolve anything")
}

func TestNewRequestRewriter_PublicModeIsEnabled(t *testing.T) {
	w := NewRequestRewriter(context.Background(), ModePublic, &stubFileService{}, nil)
	require.True(t, w.Enabled())
	assert.Equal(t, "https://cdn.example.com/resource://xifDo7NTSL300Lp1goVutw",
		w.Ref(context.Background(), "resource://xifDo7NTSL300Lp1goVutw"))
}

func TestCopyReferences_DoesNotMutateOriginals(t *testing.T) {
	w := publicRewriter("https://cdn.example.com/x.png")
	original := &types.SearchResult{
		Content:        "chunk ![c](resource://xifDo7NTSL300Lp1goVutw)",
		MatchedContent: "match ![m](resource://xifDo7NTSL300Lp1goVutw)",
		MatchedImages:  []types.MatchedImage{{ChunkID: "image-1", URL: "resource://xifDo7NTSL300Lp1goVutw"}},
		ImageInfo:      `[{"url":"resource://xifDo7NTSL300Lp1goVutw"}]`,
	}
	refs := []*types.SearchResult{original, nil}

	out := w.CopyReferences(context.Background(), refs)

	require.Len(t, out, 2)
	assert.NotSame(t, original, out[0])
	assert.Equal(t, "chunk ![c](resource://xifDo7NTSL300Lp1goVutw)", original.Content,
		"the replay buffer's copy must be untouched")
	assert.Equal(t, "chunk ![c](https://cdn.example.com/x.png)", out[0].Content)
	assert.Equal(t, "match ![m](https://cdn.example.com/x.png)", out[0].MatchedContent)
	assert.Equal(t, `[{"url":"https://cdn.example.com/x.png"}]`, out[0].ImageInfo)
	assert.Equal(t, "resource://xifDo7NTSL300Lp1goVutw", original.MatchedImages[0].URL)
	assert.Equal(t, "https://cdn.example.com/x.png", out[0].MatchedImages[0].URL)
	assert.Nil(t, out[1])
}

func TestCopyReferences_DisabledReturnsInput(t *testing.T) {
	w := NewRewriter(nil, "TEST")
	refs := []*types.SearchResult{{Content: "![a](resource://xifDo7NTSL300Lp1goVutw)"}}
	assert.Equal(t, refs, w.CopyReferences(context.Background(), refs))
}

func TestDefaultMode(t *testing.T) {
	ctx := context.Background()
	t.Setenv(EnvVar, "")
	assert.Equal(t, ModeHandle, DefaultMode(ctx))

	t.Setenv(EnvVar, "public")
	assert.Equal(t, ModePublic, DefaultMode(ctx))

	t.Setenv(EnvVar, "nonsense")
	assert.Equal(t, ModeHandle, DefaultMode(ctx), "a typo must degrade to the safe default")
}

// Anonymous surfaces (embed channels) pin the mode: neither the query parameter
// nor the deployment default may hand a visitor a credential-free URL. The
// downgrade is silent so a client that forwards the parameter keeps working.
func TestResolveMode_ForcedHandleModeWins(t *testing.T) {
	t.Setenv(EnvVar, "public")
	ctx := WithForcedHandleMode(context.Background())

	for _, queryValue := range []string{"", "public", "handle", "nonsense"} {
		mode, err := ResolveMode(ctx, queryValue)
		require.NoError(t, err, "queryValue=%q", queryValue)
		assert.Equal(t, ModeHandle, mode, "queryValue=%q", queryValue)
	}
}

// A KB-restricted API key is denied the /files proxy, so it must not receive
// anonymous file URLs through this parameter either.
func TestResolveMode_RejectsPublicForKBRestrictedKey(t *testing.T) {
	ctx := types.WithTenantAPIKeyScope(context.Background(), types.TenantAPIKeyScope{
		KnowledgeBaseIDs: types.StringArray{"kb-1"},
	})

	_, err := ResolveMode(ctx, "public")
	assert.ErrorIs(t, err, ErrPublicModeForbidden)

	// The deployment default must not smuggle it in either.
	t.Setenv(EnvVar, "public")
	_, err = ResolveMode(ctx, "")
	assert.ErrorIs(t, err, ErrPublicModeForbidden)

	// The default mode stays available: only public URLs are off limits.
	mode, err := ResolveMode(ctx, "handle")
	require.NoError(t, err)
	assert.Equal(t, ModeHandle, mode)
}

// A full-access or tenant-wide key is unaffected.
func TestResolveMode_AllowsPublicForUnrestrictedKey(t *testing.T) {
	ctx := types.WithTenantAPIKeyScope(context.Background(), types.TenantAPIKeyScope{
		Capabilities: types.StringArray{string(types.APIKeyCapabilityRetrieve)},
	})
	mode, err := ResolveMode(ctx, "public")
	require.NoError(t, err)
	assert.Equal(t, ModePublic, mode)
}

func TestResolveMode_QueryWinsOverDeployment(t *testing.T) {
	ctx := context.Background()
	t.Setenv(EnvVar, "public")

	mode, err := ResolveMode(ctx, "handle")
	require.NoError(t, err)
	assert.Equal(t, ModeHandle, mode, "an explicit query value must win")

	mode, err = ResolveMode(ctx, "")
	require.NoError(t, err)
	assert.Equal(t, ModePublic, mode)

	_, err = ResolveMode(ctx, "yes-please")
	assert.Error(t, err, "an invalid query value is a client error")
}
