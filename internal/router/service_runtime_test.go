package router

import (
	"context"
	"errors"
	"knowledge-base-core/internal/application/service/retriever"
	"knowledge-base-core/internal/types"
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

type readinessIndex struct {
	interfaces.RetrieveEngineRepository
}

func (readinessIndex) CheckConnectivity(context.Context) error                       { return nil }
func (readinessIndex) CountDocument(context.Context, string, string) (uint64, error) { return 0, nil }
func TestReadinessDependencies(t *testing.T) {
	t.Setenv("DOCREADER_ADDR", "")
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	defer sqlDB.Close()
	registry := retriever.NewRetrieveEngineRegistry(nil, nil)
	require.NoError(t, registry.Register(retriever.NewKVHybridRetrieveEngine(readinessIndex{}, types.QdrantRetrieverEngineType)))
	probe := func(failure error) int {
		r := gin.New()
		r.GET("/ready", readiness(RouterParams{Engines: registry, Operations: repository.NewSourceOperations(db), Files: readinessFiles{err: failure}}))
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/ready", nil))
		return rec.Code
	}
	require.Equal(t, 200, probe(nil))
	require.Equal(t, 503, probe(errors.New("storage unavailable")))
	require.NoError(t, sqlDB.Close())
	require.Equal(t, 503, probe(nil))
}
