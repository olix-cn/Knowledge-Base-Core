package router

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"knowledge-base-core/internal/application/repository"
	"knowledge-base-core/internal/types/interfaces"
)

type readinessFiles struct {
	interfaces.FileService
	err error
}

func (f readinessFiles) CheckConnectivity(context.Context) error { return f.err }

func TestReadinessDependencies(t *testing.T) {
	t.Setenv("DOCREADER_ADDR", "")
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	defer sqlDB.Close()
	probe := func(failure error) int {
		r := gin.New()
		r.GET("/ready", readiness(RouterParams{Operations: repository.NewSourceOperations(db), Files: readinessFiles{err: failure}}))
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/ready", nil))
		return rec.Code
	}
	require.Equal(t, 200, probe(nil))
	require.Equal(t, 503, probe(errors.New("storage unavailable")))
	require.NoError(t, sqlDB.Close())
	require.Equal(t, 503, probe(nil))
}
