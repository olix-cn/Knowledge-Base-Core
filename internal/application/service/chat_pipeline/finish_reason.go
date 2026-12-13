package chatpipeline

import "strings"

// IsLengthFinishReason recognizes provider-specific output token limits.
func IsLengthFinishReason(reason string) bool {
	switch strings.ToLower(strings.TrimSpace(reason)) {
	case "length", "max_tokens", "max_output_tokens":
		return true
	default:
		return false
	}
}
