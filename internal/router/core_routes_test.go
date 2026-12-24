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
	t.Setenv("KB_CORE_AGENT_TOOLS_ENABLED", "true")
	t.Setenv("KB_CORE_INITIALIZATION_ENABLED", "true")
	t.Setenv("KB_CORE_CHUNK_PREVIEW_ENABLED", "true")
	gin.SetMode(gin.TestMode)
	r := NewRouter(RouterParams{
		Config:           &config.Config{},
		FAQHandler:       &handler.FAQHandler{},
		WikiHandler:      &handler.WikiPageHandler{},
		ModelCredentials: &handler.ModelCredentialsHandler{},
		AuditHandler:     &handler.AuditLogHandler{},
	})

	for _, route := range []struct{ method, path string }{
		{http.MethodPost, "/api/v1/knowledge-search"},
		{http.MethodGet, "/api/v1/knowledge-bases/kb/token-usage"},
		{http.MethodGet, "/api/v1/knowledge-bases/kb/consistency"},
		{http.MethodGet, "/api/v1/operations/op1"},
		{http.MethodGet, "/api/v1/system/admin/runtime/metrics"},
		{http.MethodPost, "/api/v1/chunker/preview"},
		{http.MethodPost, "/api/v1/initialization/embedding/test"},
		{http.MethodPost, "/api/v1/initialization/rerank/check"},
		{http.MethodPost, "/api/v1/knowledge-tools/read_document"},
		{http.MethodPost, "/api/v1/knowledge-wiki-issues"},
		{http.MethodPost, "/api/v1/knowledge-bases/kb/knowledge/file"},
		{http.MethodPost, "/api/v1/knowledge-bases/kb/faq/entries"},
		{http.MethodGet, "/api/v1/faq/import/progress/task/failed-entries"},
		{http.MethodGet, "/api/v1/knowledgebase/kb/wiki/pages"},
		{http.MethodGet, "/api/v1/knowledgebase/kb/wiki/graph"},
		{http.MethodGet, "/api/v1/knowledgebase/kb/wiki/graph?mode=ego&center=concept%2Fpart"},
		{http.MethodGet, "/api/v1/knowledgebase/kb/wiki/search?q=part"},
		{http.MethodGet, "/api/v1/knowledgebase/kb/wiki/pages/concept/part"},
		{http.MethodGet, "/api/v1/system/admin/runtime/queues"},
	} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(route.method, route.path, nil))
		require.Equal(t, http.StatusUnauthorized, w.Code, "%s %s", route.method, route.path)
	}

	for _, route := range []struct{ method, path string }{
		{http.MethodPost, "/api/v1/knowledge-bases/kb/graph-search"},
		{http.MethodPut, "/api/v1/knowledge-bases/kb/pin"},
		{http.MethodPost, "/api/v1/initialization/extract/text-relation"},
		{http.MethodPost, "/api/v1/datasource/source/sync"},
		{http.MethodGet, "/api/v1/datasource/types"},
		{http.MethodGet, "/api/v1/initialization/ollama/models"},
		{http.MethodGet, "/api/v1/knowledge/doc/spans"},
		{http.MethodGet, "/api/v1/knowledge-bases/kb/hybrid-search"},
		{http.MethodPut, "/api/v1/knowledge-bases/kb/faq/import/last-result/display"},
		{http.MethodPost, "/api/v1/initialization/extract/fabri-tag"},
		{http.MethodPost, "/api/v1/initialization/extract/fabri-text"},
	} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(route.method, route.path, nil))
		require.Equal(t, http.StatusNotFound, w.Code, "%s %s", route.method, route.path)
	}
}

func TestCoreMinimalRoutes(t *testing.T) {
	for _, name := range []string{"AGENT_TOOLS", "INITIALIZATION", "CHUNK_PREVIEW"} {
		t.Setenv("KB_CORE_"+name+"_ENABLED", "false")
		require.False(t, ModuleEnabled(name))
	}
	r := NewRouter(RouterParams{Config: &config.Config{},
		FAQHandler: &handler.FAQHandler{}, WikiHandler: &handler.WikiPageHandler{},
		ModelCredentials: &handler.ModelCredentialsHandler{}, AuditHandler: &handler.AuditLogHandler{}})
	for path, status := range map[string]int{
		"/api/v1/knowledge-search":                     401,
		"/api/v1/knowledge-tools/read_document":        404,
		"/api/v1/knowledge-wiki-issues":                404,
		"/api/v1/initialization/embedding/test":        404,
		"/api/v1/initialization/rerank/check":          404,
		"/api/v1/initialization/extract/text-relation": 404,
		"/api/v1/chunker/preview":                      404,
	} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, path, nil))
		require.Equal(t, status, w.Code, path)
	}
}

func TestCoreIntegratedModulesDefaultEnabled(t *testing.T) {
	for _, name := range []string{"AGENT_TOOLS", "INITIALIZATION", "CHUNK_PREVIEW"} {
		t.Setenv("KB_CORE_"+name+"_ENABLED", "")
		require.True(t, ModuleEnabled(name), name+" should default to enabled")
	}
}
