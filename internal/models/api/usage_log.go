package api

import (
	"context"
	"strings"

	"knowledge-base-core/internal/logger"
	"knowledge-base-core/internal/types"
)

// ProviderUsage normalizes non-chat responses. Some services only report
// a total; keep their input/output split unknown rather than estimating it.
type ProviderUsage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	InputTokens      int `json:"input_tokens"`
	OutputTokens     int `json:"output_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

func (u ProviderUsage) Record(ctx context.Context, kind, model string) {
	types.RecordModelUsage(ctx, kind, model, &types.TokenUsage{
		PromptTokens:     max(u.InputTokens, u.PromptTokens),
		CompletionTokens: max(u.OutputTokens, u.CompletionTokens),
		TotalTokens:      u.TotalTokens,
	})
}

// LogUsage is called once for the final response, including streamed calls.
func LogUsage(ctx context.Context, model string, u *types.TokenUsage) {
	types.RecordModelUsage(ctx, "chat", model, u)
	if u == nil {
		return
	}
	purpose, prefixFingerprint := types.LLMCallMetadataFromContext(ctx)
	logger.Infof(ctx,
		"[LLM Usage] model=%s, purpose=%s, prompt_prefix=%s, prompt_tokens=%d, completion_tokens=%d, "+
			"total_tokens=%d, cached_tokens=%d, cache_read_tokens=%d, cache_write_tokens=%d, "+
			"cache_miss_tokens=%d, cache_hit_rate=%.1f%%, cache_reported=%t, cache_status=%s%s",
		model, purpose, prefixFingerprint, u.PromptTokens, u.CompletionTokens, u.TotalTokens,
		u.CachedTokens, u.CacheReadTokens, u.CacheWriteTokens, u.CacheMissTokens,
		u.PromptCacheHitRate(), u.CacheReported, u.CacheStatus, usageAttribution(ctx))
}

// usageAttribution renders the ", session_id=…, principal=…" suffix that
// attributes a usage line to the session and terminal principal that
// triggered the call. Calls that run outside a session or without a resolved
// principal (document parsing, title generation, background jobs) render an
// empty suffix, keeping their lines byte-identical to before.
func usageAttribution(ctx context.Context) string {
	var b strings.Builder
	if sessionID, ok := types.SessionIDFromContext(ctx); ok && sessionID != "" {
		b.WriteString(", session_id=")
		b.WriteString(sessionID)
	}
	if principal, ok := types.PrincipalFromContext(ctx); ok {
		b.WriteString(", principal=")
		b.WriteString(principal.Type)
		b.WriteString(":")
		b.WriteString(principal.ID)
	}
	return b.String()
}
