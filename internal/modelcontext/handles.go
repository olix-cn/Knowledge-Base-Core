package modelcontext

import (
	"fmt"
	"strings"
	"sync"
)

// HandleTable maps compact Wiki prompt handles to durable slugs or chunk IDs.
type HandleTable struct {
	mu            sync.RWMutex
	prefix        string
	width         int
	next          int
	handleByValue map[string]string
	valueByHandle map[string]string
}

// NewHandleTable creates a handle space such as c000 (prefix=c, width=3,
// start=0) or ref-1 (prefix=ref-, width=0, start=1).
func NewHandleTable(prefix string, width, start int) *HandleTable {
	return &HandleTable{
		prefix:        prefix,
		width:         width,
		next:          start,
		handleByValue: make(map[string]string),
		valueByHandle: make(map[string]string),
	}
}

// Register returns the stable handle assigned to value in this table.
func (t *HandleTable) Register(value string) string {
	if t == nil {
		return ""
	}
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if handle, ok := t.handleByValue[value]; ok {
		return handle
	}
	handle := fmt.Sprintf("%s%0*d", t.prefix, t.width, t.next)
	t.next++
	t.handleByValue[value] = handle
	t.valueByHandle[handle] = value
	return handle
}

// Handle returns an already registered handle without creating one.
func (t *HandleTable) Handle(value string) (string, bool) {
	if t == nil {
		return "", false
	}
	t.mu.RLock()
	defer t.mu.RUnlock()
	handle, ok := t.handleByValue[value]
	return handle, ok
}

// Resolve converts a known model handle back to its durable value.
func (t *HandleTable) Resolve(handle string) (string, bool) {
	if t == nil {
		return "", false
	}
	t.mu.RLock()
	defer t.mu.RUnlock()
	value, ok := t.valueByHandle[strings.TrimSpace(handle)]
	return value, ok
}

func (t *HandleTable) Empty() bool {
	return t.Len() == 0
}

func (t *HandleTable) Len() int {
	if t == nil {
		return 0
	}
	t.mu.RLock()
	defer t.mu.RUnlock()
	return len(t.valueByHandle)
}
