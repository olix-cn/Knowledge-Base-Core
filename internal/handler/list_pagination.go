package handler

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	apperrors "knowledge-base-core/internal/errors"
)

const (
	defaultSearchLimit = 20
	maxSearchLimit     = 100
)

// parseOffsetPagination parses ?offset and ?limit for offset-based search
// endpoints. Omitted keys default to offset=0 and limit=20.
func parseOffsetPagination(c *gin.Context) (offset, limit int, ok bool) {
	limit = defaultSearchLimit

	if s := strings.TrimSpace(c.Query("offset")); s != "" {
		parsedOffset, err := strconv.Atoi(s)
		if err != nil || parsedOffset < 0 {
			c.Error(apperrors.NewValidationError("offset must be a non-negative integer"))
			return 0, 0, false
		}
		offset = parsedOffset
	}
	if s := strings.TrimSpace(c.Query("limit")); s != "" {
		parsedLimit, err := strconv.Atoi(s)
		if err != nil || parsedLimit < 1 || parsedLimit > maxSearchLimit {
			c.Error(apperrors.NewValidationError(fmt.Sprintf("limit must be between 1 and %d", maxSearchLimit)))
			return 0, 0, false
		}
		limit = parsedLimit
	}
	return offset, limit, true
}
