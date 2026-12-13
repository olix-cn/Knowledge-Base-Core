package container

import (
	"os"
	"testing"

	"knowledge-base-core/internal/types"
	"knowledge-base-core/internal/utils"
)

func TestMain(m *testing.M) {
	// Engine wiring tests intentionally use loopback httptest servers.
	utils.SetSSRFWhitelistFromRaw("127.0.0.1,::1,localhost")
	code := m.Run()
	utils.SetSSRFWhitelistFromRaw("")
	os.Exit(code)
}

func TestValidateRuntimeVectorStoreAddressesRejectsUnsafeEndpoints(t *testing.T) {
	tests := []types.VectorStore{
		{EngineType: types.QdrantRetrieverEngineType, ConnectionConfig: types.ConnectionConfig{Host: "169.254.169.254", Port: 6334}},
	}
	for _, store := range tests {
		if err := validateRuntimeVectorStoreAddresses(store); err == nil {
			t.Fatalf("expected %s unsafe address to be rejected", store.EngineType)
		}
	}
}

func TestValidateRuntimeVectorStoreAddressesRejectsRetiredEngines(t *testing.T) {
	for _, engineType := range []types.RetrieverEngineType{
		types.RetrieverEngineType("postgres"),
		types.RetrieverEngineType("sqlite"),
	} {
		if err := validateRuntimeVectorStoreAddresses(types.VectorStore{EngineType: engineType}); err == nil {
			t.Fatalf("accepted unsupported engine %s", engineType)
		}
	}
}
