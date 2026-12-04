package handler

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"knowledge-base-core/internal/types"
	"knowledge-base-core/internal/types/interfaces"
)

type importReportKnowledge struct {
	interfaces.KnowledgeService
	progress *types.FAQImportProgress
}

func (s importReportKnowledge) GetFAQImportProgress(context.Context, string) (*types.FAQImportProgress, error) {
	return s.progress, nil
}

type importReportKB struct {
	interfaces.KnowledgeBaseService
}

func (importReportKB) GetKnowledgeBaseByID(_ context.Context, id string) (*types.KnowledgeBase, error) {
	return &types.KnowledgeBase{ID: id, TenantID: 7}, nil
}

type importReportFiles struct {
	interfaces.FileService
	opened string
}

func (s *importReportFiles) GetFile(_ context.Context, ref string) (io.ReadCloser, error) {
	s.opened = ref
	return io.NopCloser(strings.NewReader("reason,question\ninvalid,question\n")), nil
}

func TestFAQImportReportUsesCurrentTenantAndKBScope(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const (
		path = "/faq/import/progress/faq_import_7_1704628851692_ab123456_kb"
		ref  = "resource://xifDo7NTSL300Lp1goVutw"
	)
	progress := &types.FAQImportProgress{
		KBID: "kb", FailedEntriesFile: ref, FailedEntriesURL: "/api/v1" + path + "/failed-entries",
	}
	files := &importReportFiles{}
	handler := NewFAQHandler(importReportKnowledge{progress: progress}, importReportKB{}, files)
	router := gin.New()
	router.Use(errorCapture())
	router.GET("/faq/import/progress/:task_id", handler.GetImportProgress)
	router.GET("/faq/import/progress/:task_id/failed-entries", handler.DownloadImportFailures)

	request := func(tenant uint64, kbID, route string) *httptest.ResponseRecorder {
		t.Helper()
		ctx := context.WithValue(context.Background(), types.TenantIDContextKey, tenant)
		ctx = types.WithTenantAPIKeyScope(ctx, types.TenantAPIKeyScope{
			ScopeType: types.APIKeyScopeTenant, KnowledgeBaseIDs: types.StringArray{kbID},
		})
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, route, nil).WithContext(ctx))
		return w
	}

	require.Equal(t, http.StatusNotFound, request(8, "kb", path+"/failed-entries").Code)
	require.Equal(t, http.StatusForbidden, request(7, "other", path).Code)
	require.Equal(t, http.StatusForbidden, request(7, "other", path+"/failed-entries").Code)
	require.Empty(t, files.opened)

	status := request(7, "kb", path)
	require.Equal(t, http.StatusOK, status.Code)
	require.Contains(t, status.Body.String(), progress.FailedEntriesURL)
	require.NotContains(t, status.Body.String(), ref)
	report := request(7, "kb", path+"/failed-entries")
	require.Equal(t, http.StatusOK, report.Code)
	require.Equal(t, ref, files.opened)
	require.Contains(t, report.Header().Get("Content-Disposition"), "attachment")
	require.Equal(t, "reason,question\ninvalid,question\n", report.Body.String())
}
