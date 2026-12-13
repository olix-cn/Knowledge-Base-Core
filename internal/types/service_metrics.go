package types

import (
	"sync"
	"time"
)

type StageMetric struct {
	Calls       int64 `json:"calls"`
	Failures    int64 `json:"failures"`
	TotalMicros int64 `json:"total_us"`
	MaxMicros   int64 `json:"max_us"`
}

var stages = struct {
	sync.Mutex
	data map[string]StageMetric
}{data: make(map[string]StageMetric)}

// Only fixed stage names are recorded; never include queries or identifiers.
func ObserveStage(stage string, start time.Time, failed bool) {
	elapsed := time.Since(start).Microseconds()
	stages.Lock()
	defer stages.Unlock()
	m := stages.data[stage]
	m.Calls++
	if failed {
		m.Failures++
	}
	m.TotalMicros += elapsed
	m.MaxMicros = max(m.MaxMicros, elapsed)
	stages.data[stage] = m
}

func StageMetrics() map[string]StageMetric {
	stages.Lock()
	defer stages.Unlock()
	out := make(map[string]StageMetric, len(stages.data))
	for key, value := range stages.data {
		out[key] = value
	}
	return out
}
