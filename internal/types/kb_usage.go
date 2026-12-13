package types

import "context"

type UsageRecorder interface {
	RecordUsage(context.Context, uint64, string, string, string, *TokenUsage)
}

// No single owner exists for a shared query embedding or rerank.
func WithUsageScope(ctx context.Context, ids ...string) context.Context {
	var id string
	if len(ids) == 1 {
		id = ids[0]
	}
	return context.WithValue(ctx, UsageScopeContextKey, id)
}

func RecordModelUsage(ctx context.Context, kind, model string, usage *TokenUsage) {
	if ctx == nil {
		return
	}
	recorder, _ := ctx.Value(UsageRecorderContextKey).(UsageRecorder)
	kbID, _ := ctx.Value(UsageScopeContextKey).(string)
	tenantID, ok := TenantIDFromContext(ctx)
	if recorder != nil && kbID != "" && ok && tenantID != 0 {
		recorder.RecordUsage(ctx, tenantID, kbID, kind, model, usage)
	}
}
