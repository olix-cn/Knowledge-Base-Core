package router

import (
	"context"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"knowledge-base-core/internal/application/repository"
	"knowledge-base-core/internal/application/service/retriever"
	"knowledge-base-core/internal/types"
)

func ModuleEnabled(name string) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("KB_CORE_" + name + "_ENABLED"))) {
	case "false", "off", "0":
		return false
	}
	return true
}

func readiness(p RouterParams) gin.HandlerFunc {
	var mu sync.Mutex
	var checked time.Time
	var status int
	var checks map[string]bool
	return func(c *gin.Context) {
		mu.Lock()
		defer mu.Unlock()
		if time.Since(checked) > 2*time.Second {
			ctx, cancel := context.WithTimeout(c.Request.Context(), 1500*time.Millisecond)
			defer cancel()
			probes := map[string]func() bool{
				"qdrant": func() bool {
					engine, err := p.Engines.GetRetrieveEngineService(types.QdrantRetrieverEngineType)
					probe := retriever.Diagnostics(engine)
					return err == nil && probe != nil && probe.CheckConnectivity(ctx) == nil
				},
				"database": func() bool {
					if p.Operations == nil || p.Operations.DB == nil {
						return false
					}
					db, err := p.Operations.DB.DB()
					return err == nil && db.PingContext(ctx) == nil
				},
				"storage": func() bool { return p.Files != nil && p.Files.CheckConnectivity(ctx) == nil },
			}
			if p.Redis != nil {
				probes["queue"] = func() bool { return p.Redis.Ping(ctx).Err() == nil }
			}
			if os.Getenv("DOCREADER_ADDR") != "" {
				probes["docreader"] = func() bool {
					if p.Reader == nil {
						return false
					}
					if probe, ok := p.Reader.(interface{ Ready(context.Context) bool }); ok {
						return probe.Ready(ctx)
					}
					return p.Reader.IsConnected()
				}
			}
			// A slow dependency must not consume the deadline of another probe.
			checks = make(map[string]bool, len(probes))
			done := make(chan string, len(probes))
			for name, probe := range probes {
				checks[name] = false
				go func() {
					healthy := ""
					defer func() { _ = recover(); done <- healthy }()
					if probe() {
						healthy = name
					}
				}()
			}
		collect:
			for range probes {
				select {
				case name := <-done:
					if name != "" {
						checks[name] = true
					}
				case <-ctx.Done():
					break collect
				}
			}
			status = http.StatusOK
			for _, ok := range checks {
				if !ok {
					status = http.StatusServiceUnavailable
				}
			}
			checked = time.Now()
		}
		c.JSON(status, gin.H{"ready": status == http.StatusOK, "checks": checks})
	}
}

func runtimeMetrics(p RouterParams) gin.HandlerFunc {
	return func(c *gin.Context) {
		ctx := c.Request.Context()
		data := gin.H{"stages": types.StageMetrics()}
		if p.Inspector != nil {
			stats, supported, err := p.Inspector.QueueStats(ctx)
			data["queues_available"] = supported && err == nil
			if supported && err == nil {
				data["queues"] = stats
			}
		}
		if p.Operations != nil {
			var pending, retries int64
			err := p.Operations.DB.WithContext(ctx).Model(&repository.SourceCleanup{}).
				Where("abandoned_at IS NULL").
				Select("COUNT(*), COALESCE(SUM(attempts),0)").Row().Scan(&pending, &retries)
			if err == nil {
				data["cleanup_pending"] = pending
				data["cleanup_attempts"] = retries
			}
			var abandoned int64
			if countErr := p.Operations.DB.WithContext(ctx).Model(&repository.SourceCleanup{}).
				Where("abandoned_at IS NOT NULL").Count(&abandoned).Error; countErr == nil {
				data["cleanup_abandoned"] = abandoned
			}
		}
		c.JSON(http.StatusOK, gin.H{"success": true, "data": data})
	}
}
