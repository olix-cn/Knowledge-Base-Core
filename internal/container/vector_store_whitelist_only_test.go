package container

import (
	"errors"
	"testing"

	secutils "knowledge-base-core/internal/utils"
)

func whitelistOnly(t *testing.T, whitelist, only string) {
	t.Helper()
	t.Setenv("SSRF_WHITELIST", whitelist)
	t.Setenv("SSRF_WHITELIST_EXTRA", "")
	t.Setenv("SSRF_DNS_WHITELIST_ONLY", only)
	secutils.ResetSSRFWhitelistForTest()
	t.Cleanup(secutils.ResetSSRFWhitelistForTest)
}

// gRPC resolves its own target before any dialer runs, so an env-configured
// vector store host can only be judged before the client exists (#3378).
// Both helpers must refuse without opening a connection.
func TestEnvVectorStoreClientsRefuseNonWhitelistedHost(t *testing.T) {
	whitelistOnly(t, "qdrant", "true")

	_, err := newEnvQdrantClient("outside.invalid", 6334, "", false)
	if !errors.Is(err, secutils.ErrSSRFHostNotWhitelisted) {
		t.Fatalf("qdrant: expected the whitelist refusal, got %v", err)
	}

}

func TestEnvVectorStoreClientsIgnoreTheWhitelistWhenTheModeIsOff(t *testing.T) {
	whitelistOnly(t, "qdrant", "false")

	_, err := newEnvQdrantClient("outside.invalid", 6334, "", false)
	if errors.Is(err, secutils.ErrSSRFHostNotWhitelisted) {
		t.Fatalf("with the mode off nothing is refused for being off-whitelist, got %v", err)
	}
}
