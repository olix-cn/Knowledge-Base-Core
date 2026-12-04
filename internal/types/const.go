package types

// ContextKey defines a type for context keys to avoid string collision
type ContextKey string

const (
	// TenantIDContextKey scopes execution (repository/model queries).
	TenantIDContextKey ContextKey = "TenantID"
	// CallerContextKey captures the authenticated resource caller.
	CallerContextKey ContextKey = "ResourceCaller"
	// KBGrantsContextKey carries immutable operation grants.
	KBGrantsContextKey ContextKey = "ResourceKBGrants"
	// KBTransferContextKey carries one admitted resource pair.
	KBTransferContextKey ContextKey = "ResourceKBTransfer"
	// SharedAgentGrantContextKey carries an authorized agent read scope.
	SharedAgentGrantContextKey ContextKey = "ResourceSharedAgentGrant"
	// TenantInfoContextKey is the context key for tenant information
	TenantInfoContextKey ContextKey = "TenantInfo"
	// RequestIDContextKey is the context key for request ID
	RequestIDContextKey ContextKey = "RequestID"
	// LoggerContextKey is the context key for logger
	LoggerContextKey ContextKey = "Logger"
	// UserContextKey is the context key for user information
	UserContextKey ContextKey = "User"
	// UserIDContextKey is the context key for user ID
	UserIDContextKey ContextKey = "UserID"
	// PrincipalContextKey is the context key for the terminal caller principal.
	PrincipalContextKey ContextKey = "Principal"
	// PrincipalAuthSourceContextKey records how the auth middleware verified
	// the principal (web session, API key mode, embed, IM, MCP endpoint).
	PrincipalAuthSourceContextKey ContextKey = "PrincipalAuthSource"
	// TenantAPIKeyScopeContextKey carries per-API-key operation and KB scopes.
	TenantAPIKeyScopeContextKey ContextKey = "TenantAPIKeyScope"
	// AuditAPIKeyContextKey carries the API key id/name for activity
	// attribution only. It is not an authorization grant.
	AuditAPIKeyContextKey ContextKey = "AuditAPIKey"
	// TenantRoleContextKey is the context key for the caller's TenantRole
	// in the currently active tenant (loaded by the auth middleware from
	// the tenant_members table). See TenantRoleFromContext.
	TenantRoleContextKey ContextKey = "TenantRole"
	// SessionIDContextKey carries optional request metadata for model providers.
	SessionIDContextKey ContextKey = "SessionID"
	// EmbedQueryContextKey marks an embedding call as a search query; see
	// WithEmbedQuery.
	EmbedQueryContextKey ContextKey = "EmbedQuery"
	// WikiEditSourceContextKey carries who is authoring the current wiki
	// page write (user / agent / revert). Absent means the wiki ingest
	// pipeline. See types.WithWikiEditSource.
	WikiEditSourceContextKey ContextKey = "WikiEditSource"
	// WikiShrinkAllowedContextKey marks one wiki page write as allowed to
	// remove table rows the stored page still has; see
	// types.WithWikiShrinkAllowed.
	WikiShrinkAllowedContextKey ContextKey = "WikiShrinkAllowed"
	// LanguageContextKey is the context key for user language preference (e.g. "zh-CN", "en-US")
	LanguageContextKey ContextKey = "Language"
	// LangfuseTraceContextKey carries the active Langfuse *Trace across the
	// request lifecycle. Defined here (not inside the langfuse package) so
	// that logger.CloneContext can preserve it without importing langfuse.
	LangfuseTraceContextKey ContextKey = "LangfuseTrace"
	// SystemAdminContextKey is the context key indicating whether the user is a system administrator
	SystemAdminContextKey ContextKey = "SystemAdmin"
	// BackgroundTaskContextKey marks a context whose model calls originate from
	// an asynq background worker (document parse / summary / question / graph /
	// multimodal enrichment) rather than a user-facing HTTP request. The chat
	// concurrency governor uses this to throttle only background LLM traffic,
	// leaving interactive chat latency untouched. See WithBackgroundTask.
	BackgroundTaskContextKey ContextKey = "BackgroundTask"
	// LLMCallPurposeContextKey labels the product-level reason for a model
	// request (for example agent_round or wiki_page_modify).
	LLMCallPurposeContextKey ContextKey = "LLMCallPurpose"
	// LLMPromptPrefixFingerprintContextKey carries a non-sensitive hash of the
	// intended reusable prompt prefix for cache diagnostics.
	LLMPromptPrefixFingerprintContextKey ContextKey = "LLMPromptPrefixFingerprint"
)

// String returns the string representation of the context key
func (c ContextKey) String() string {
	return string(c)
}
