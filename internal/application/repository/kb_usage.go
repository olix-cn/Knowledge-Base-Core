package repository

import (
	"context"
	"time"

	"gorm.io/gorm"
	"knowledge-base-core/internal/logger"
	"knowledge-base-core/internal/types"
)

type KBUsage struct{ db *gorm.DB }

func NewKBUsage(db *gorm.DB) *KBUsage { return &KBUsage{db: db} }

type UsageCounts struct {
	Calls           int64 `json:"calls"`
	UnreportedCalls int64 `json:"unreported_calls"`
	InputTokens     int64 `json:"input_tokens"`
	OutputTokens    int64 `json:"output_tokens"`
	TotalTokens     int64 `json:"total_tokens"`
}

type UsageRow struct {
	Day   string `json:"day"`
	Kind  string `json:"kind"`
	Model string `json:"model"`
	UsageCounts
}

func (s *KBUsage) RecordUsage(ctx context.Context, tenantID uint64, kbID, kind, model string, usage *types.TokenUsage) {
	if s == nil {
		return
	}
	var input, output, total, missing int64
	if usage != nil {
		input = max(0, int64(usage.PromptTokens))
		output = max(0, int64(usage.CompletionTokens))
		total = int64(usage.TotalTokens)
	}
	if total <= 0 {
		total = input + output
	}
	if total == 0 {
		missing = 1
	}
	// A completed model call can outlive the caller's deadline.
	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	err := s.db.WithContext(writeCtx).Exec(`
		INSERT INTO kb_token_usage
			(tenant_id, knowledge_base_id, day, kind, model, calls, unreported_calls, input_tokens, output_tokens, total_tokens)
		VALUES (?, ?, ?, ?, ?, 1, ?, ?, ?, ?)
		ON CONFLICT (tenant_id, knowledge_base_id, day, kind, model) DO UPDATE SET
			calls = kb_token_usage.calls + 1,
			unreported_calls = kb_token_usage.unreported_calls + excluded.unreported_calls,
			input_tokens = kb_token_usage.input_tokens + excluded.input_tokens,
			output_tokens = kb_token_usage.output_tokens + excluded.output_tokens,
			total_tokens = kb_token_usage.total_tokens + excluded.total_tokens`,
		tenantID, kbID, time.Now().UTC().Format(time.DateOnly), kind, model, missing, input, output, total).Error
	if err != nil {
		logger.Warnf(ctx, "Record model usage for knowledge base %s: %v", kbID, err)
	}
}

func (s *KBUsage) List(ctx context.Context, tenantID uint64, kbID, from, to string) ([]UsageRow, error) {
	rows := make([]UsageRow, 0)
	err := s.db.WithContext(ctx).Table("kb_token_usage").
		Select("day, kind, model, calls, unreported_calls, input_tokens, output_tokens, total_tokens").
		Where("tenant_id = ? AND knowledge_base_id = ? AND day BETWEEN ? AND ?", tenantID, kbID, from, to).
		Order("day, kind, model").Scan(&rows).Error
	return rows, err
}
