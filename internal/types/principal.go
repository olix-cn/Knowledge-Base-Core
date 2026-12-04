package types

import (
	"context"
	"strings"
)

const (
	PrincipalWebUser         = "web_user"
	PrincipalAPITenant       = "api_tenant"
	PrincipalAPIPlatform     = "api_platform"
	PrincipalAPIExternalUser = "api_external_user"
	PrincipalIMUser          = "im_user"
	PrincipalEmbedChannel    = "embed_channel"
	PrincipalEmbedSession    = "embed_session"
	PrincipalEmbedVisitor    = "embed_visitor"
	PrincipalEmbedUser       = "embed_user"
	PrincipalMCPEndpoint     = "mcp_endpoint"
)

// Principal represents the terminal caller for per-subject isolation features.
// It is intentionally separate from UserID: many principals, such as IM users
// or embed visitors, are not Knowledge Base Core accounts and must not imply RBAC rights.
type Principal struct {
	Type string
	ID   string
	// ActingVia names what acts for this principal without them present,
	// e.g. "automation:<id>". Empty when the principal acts in person. It
	// does not change who is authorized or StorageID: the principal still
	// owns the run and answers its approvals.
	ActingVia string
}

func (p Principal) Normalize() Principal {
	return Principal{
		Type:      strings.TrimSpace(p.Type),
		ID:        strings.TrimSpace(p.ID),
		ActingVia: strings.TrimSpace(p.ActingVia),
	}
}

func (p Principal) Valid() bool {
	p = p.Normalize()
	return p.Type != "" && p.ID != ""
}

func (p Principal) StorageID() string {
	p = p.Normalize()
	if !p.Valid() {
		return ""
	}
	return p.Type + ":" + p.ID
}

func WithPrincipal(ctx context.Context, principal Principal) context.Context {
	principal = principal.Normalize()
	if !principal.Valid() {
		return ctx
	}
	return context.WithValue(ctx, PrincipalContextKey, principal)
}

func PrincipalFromContext(ctx context.Context) (Principal, bool) {
	if ctx == nil {
		return Principal{}, false
	}
	if p, ok := ctx.Value(PrincipalContextKey).(Principal); ok && p.Valid() {
		return p.Normalize(), true
	}
	if uid, ok := UserIDFromContext(ctx); ok && strings.TrimSpace(uid) != "" {
		return Principal{Type: PrincipalWebUser, ID: uid}, true
	}
	return Principal{}, false
}

// Authentication source labels used for principal and audit context.
const (
	AuthSourceWeb             = "web"
	AuthSourceAPITenantKey    = "api_tenant_key"
	AuthSourceAPIPlatformKey  = "api_platform_key"
	AuthSourceAPIDirectHeader = "api_direct_header"
	AuthSourceAPISignedToken  = "api_signed_token"
	AuthSourceEmbed           = "embed"
	AuthSourceIM              = "im"
	AuthSourceMCPEndpoint     = "mcp_endpoint"
	AuthSourceInternal        = "internal"
	AuthSourceUnknown         = "unknown"
)

// WithPrincipalAuthSource records how the request's principal was verified.
func WithPrincipalAuthSource(ctx context.Context, source string) context.Context {
	source = strings.TrimSpace(source)
	if source == "" {
		return ctx
	}
	return context.WithValue(ctx, PrincipalAuthSourceContextKey, source)
}

// PrincipalAuthSourceFromContext returns "" when no auth middleware ran.
func PrincipalAuthSourceFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	if v, ok := ctx.Value(PrincipalAuthSourceContextKey).(string); ok {
		return strings.TrimSpace(v)
	}
	return ""
}
