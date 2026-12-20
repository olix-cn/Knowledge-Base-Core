package middleware

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apperrors "knowledge-base-core/internal/errors"
)

func TestErrorHandler_SanitizesInternalErrors(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(ErrorHandler())
	router.GET("/internal", func(c *gin.Context) {
		_ = c.Error(apperrors.NewInternalServerError(
			`pq: password authentication failed for user "kb" at /var/lib/secret/db`,
		).WithDetails("dsn=postgres://kb:topsecret@db/kb"))
	})

	request := httptest.NewRequest(http.MethodGet, "/internal", nil)
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)

	require.Equal(t, http.StatusInternalServerError, response.Code)
	body := response.Body.String()
	assert.NotContains(t, body, "password")
	assert.NotContains(t, body, "topsecret")
	assert.NotContains(t, body, "/var/lib/secret")
	assert.NotContains(t, body, "dsn=")
	var parsed struct {
		Success bool `json:"success"`
		Error   struct {
			Code    apperrors.ErrorCode `json:"code"`
			Message string              `json:"message"`
			Details any                 `json:"details"`
		} `json:"error"`
	}
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &parsed))
	assert.False(t, parsed.Success)
	assert.Equal(t, apperrors.ErrInternalServer, parsed.Error.Code)
	assert.Equal(t, "Internal server error", parsed.Error.Message)
	assert.Nil(t, parsed.Error.Details)
	// Non-internal errors keep their structured message/details.
	router2 := gin.New()
	router2.Use(ErrorHandler())
	router2.GET("/bad", func(c *gin.Context) {
		_ = c.Error(apperrors.NewBadRequestError("invalid field").WithDetails("name"))
	})
	rec := httptest.NewRecorder()
	router2.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/bad", nil))
	require.Equal(t, http.StatusBadRequest, rec.Code)
	assert.True(t, strings.Contains(rec.Body.String(), `"message":"invalid field"`))
}
