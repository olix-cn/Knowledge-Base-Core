package router

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"knowledge-base-core/internal/config"
	"knowledge-base-core/internal/handler"
)

func TestCoreRoutesKeepKnowledgeAndDropUIHelpers(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := NewRouter(RouterParams{
		Config:           &config.Config{},
		FAQHandler:       &handler.FAQHandler{},
		GraphHandler:     &handler.GraphSearchHandler{},
		WikiHandler:      &handler.WikiPageHandler{},
		ModelCredentials: &handler.ModelCredentialsHandler{},
		AuditHandler:     &handler.AuditLogHandler{},
	})

	for _, route := range []struct{ method, path string }{
		{http.MethodPost, "/api/v1/knowledge-search"},
		{http.MethodPost, "/api/v1/knowledge-tools/read_document"},
		{http.MethodPost, "/api/v1/knowledge-wiki-issues"},
		{http.MethodPost, "/api/v1/knowledge-bases/kb/knowledge/file"},
		{http.MethodPost, "/api/v1/knowledge-bases/kb/faq/entries"},
		{http.MethodGet, "/api/v1/faq/import/progress/task/failed-entries"},
		{http.MethodGet, "/api/v1/knowledgebase/kb/wiki/pages"},
		{http.MethodGet, "/api/v1/knowledgebase/kb/wiki/graph"},
		{http.MethodPost, "/api/v1/knowledge-bases/kb/graph-search"},
		{http.MethodPost, "/api/v1/initialization/extract/text-relation"},
		{http.MethodPost, "/api/v1/datasource/source/sync"},
		{http.MethodGet, "/api/v1/system/admin/runtime/queues"},
	} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(route.method, route.path, nil))
		require.Equal(t, http.StatusUnauthorized, w.Code, "%s %s", route.method, route.path)
	}

	for _, route := range []struct{ method, path string }{
		{http.MethodPut, "/api/v1/knowledge-bases/kb/pin"},
		{http.MethodPut, "/api/v1/knowledge-bases/kb/faq/import/last-result/display"},
		{http.MethodPost, "/api/v1/initialization/extract/fabri-tag"},
		{http.MethodPost, "/api/v1/initialization/extract/fabri-text"},
	} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(route.method, route.path, nil))
		require.Equal(t, http.StatusNotFound, w.Code, "%s %s", route.method, route.path)
	}
}
