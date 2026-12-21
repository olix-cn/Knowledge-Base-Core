package handler

import "strings"

// Return categories only. Never echo a substring of an upstream error: it may
// include credentials, signed URLs or document content. Categories are hints.
func runtimeErrorCategory(raw string) string {
	if raw == "" {
		return "none"
	}
	s := strings.ToLower(raw)
	switch {
	case strings.Contains(s, "rate limit"), strings.Contains(s, "too many requests"), strings.Contains(s, "status 429"):
		return "rate_limited"
	case strings.Contains(s, "deadline exceeded"), strings.Contains(s, "timeout"), strings.Contains(s, "timed out"):
		return "timeout"
	case strings.Contains(s, "unauthorized"),
		strings.Contains(s, "authentication"),
		strings.Contains(s, "permission denied"),
		strings.Contains(s, "forbidden"):
		return "access_denied"
	case strings.Contains(s, "connection refused"),
		strings.Contains(s, "no such host"),
		strings.Contains(s, "network unreachable"):
		return "connection_failed"
	case strings.Contains(s, "not found"), strings.Contains(s, "no such file"):
		return "not_found"
	default:
		return "unknown"
	}
}
