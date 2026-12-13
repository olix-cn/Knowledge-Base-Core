package handler

import (
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"knowledge-base-core/internal/application/repository"
	apperrors "knowledge-base-core/internal/errors"
	"knowledge-base-core/internal/types"
)

func (h *KnowledgeBaseHandler) TokenUsage(c *gin.Context) {
	kb, _, _, _, err := h.validateAndGetKnowledgeBase(c)
	if err != nil {
		_ = c.Error(err)
		return
	}
	ctx := c.Request.Context()
	tenantID, ok := types.TenantIDFromContext(ctx)
	if !ok || kb == nil || kb.TenantID != tenantID {
		_ = c.Error(apperrors.NewForbiddenError("Knowledge base owner required"))
		return
	}
	to, err := time.Parse(time.DateOnly, c.DefaultQuery("to", time.Now().UTC().Format(time.DateOnly)))
	if err != nil {
		_ = c.Error(apperrors.NewBadRequestError("to must be YYYY-MM-DD"))
		return
	}
	from, err := time.Parse(time.DateOnly, c.DefaultQuery("from", to.AddDate(0, 0, -29).Format(time.DateOnly)))
	if err != nil || from.After(to) || !to.Before(from.AddDate(0, 0, 366)) {
		_ = c.Error(apperrors.NewBadRequestError("Use YYYY-MM-DD and a range of 1 to 366 days"))
		return
	}
	start, end := from.Format(time.DateOnly), to.Format(time.DateOnly)
	store, _ := ctx.Value(types.UsageRecorderContextKey).(*repository.KBUsage)
	if store == nil {
		_ = c.Error(apperrors.NewInternalServerError("Token usage unavailable"))
		return
	}
	rows, err := store.List(ctx, tenantID, kb.ID, start, end)
	if err != nil {
		_ = c.Error(apperrors.NewInternalServerError("Could not load token usage"))
		return
	}
	var total repository.UsageCounts
	for _, row := range rows {
		total.Calls += row.Calls
		total.UnreportedCalls += row.UnreportedCalls
		total.InputTokens += row.InputTokens
		total.OutputTokens += row.OutputTokens
		total.TotalTokens += row.TotalTokens
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{
		"knowledge_base_id": kb.ID, "from": start, "to": end, "timezone": "UTC",
		"totals": total, "breakdown": rows,
	}})
}
