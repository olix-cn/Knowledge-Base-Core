package types

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// ---------------------------------------------------------------------------
// PR2 additions: env store builder, response DTO, types metadata
// ---------------------------------------------------------------------------

// mockEnvLookup creates a simple env lookup function from a map.
func mockEnvLookup(env map[string]string) EnvLookupFunc {
	return func(key string) string {
		return env[key]
	}
}

func TestIsEnvStoreID(t *testing.T) {
	tests := []struct {
		name     string
		id       string
		expected bool
	}{
		{"env postgres ID", "__env_postgres__", true},
		{"env elasticsearch ID", "__env_elasticsearch_v8__", true},
		{"env prefix only", "__env_", true},
		{"UUID ID", "550e8400-e29b-41d4-a716-446655440000", false},
		{"empty string", "", false},
		{"similar but not prefix", "_env_postgres__", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.expected, IsEnvStoreID(tt.id))
		})
	}
}

func TestQdrantEnvSettings(t *testing.T) {
	for _, tt := range []struct {
		name       string
		env        map[string]string
		connection ConnectionConfig
		collection string
	}{
		{
			name:       "defaults",
			connection: ConnectionConfig{Host: "localhost", Port: 6334},
			collection: "kbcore_embeddings",
		},
		{
			name: "custom settings",
			env: map[string]string{
				"QDRANT_HOST": "vectors.example", "QDRANT_PORT": "7443",
				"QDRANT_API_KEY": "secret", "QDRANT_USE_TLS": "true",
				"QDRANT_COLLECTION": "custom_vectors",
			},
			connection: ConnectionConfig{Host: "vectors.example", Port: 7443, APIKey: "secret", UseTLS: true},
			collection: "custom_vectors",
		},
		{
			name:       "invalid port uses default",
			env:        map[string]string{"QDRANT_PORT": "invalid"},
			connection: ConnectionConfig{Host: "localhost", Port: 6334},
			collection: "kbcore_embeddings",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			store := FindEnvVectorStore("qdrant", mockEnvLookup(tt.env), "__env_qdrant__")
			require.NotNil(t, store)
			assert.Equal(t, tt.connection, store.ConnectionConfig)
			assert.Equal(t, tt.connection.GetEndpoint(), store.ConnectionConfig.GetEndpoint())
			assert.Equal(t, tt.collection, store.IndexConfig.GetIndexNameOrDefault(QdrantRetrieverEngineType))
		})
	}
}

func TestQdrantEnvTLSCompatibility(t *testing.T) {
	for _, tt := range []struct {
		value string
		want  bool
	}{
		{"", false},
		{"false", false},
		{" FaLsE ", false},
		{"0", false},
		{" 0 ", false},
		{"true", true},
		{" TRUE ", true},
		{"1", true},
		{"yes", true},
		{"off", true},
		{" ", true},
	} {
		t.Run(tt.value, func(t *testing.T) {
			store := FindEnvVectorStore("qdrant", mockEnvLookup(map[string]string{
				"QDRANT_USE_TLS": tt.value,
			}), "__env_qdrant__")
			require.NotNil(t, store)
			assert.Equal(t, tt.want, store.ConnectionConfig.UseTLS)
		})
	}
}

func TestVectorStore_Validate(t *testing.T) {
	valid := VectorStore{
		Name:       "test-store",
		EngineType: QdrantRetrieverEngineType,
		TenantID:   1,
	}

	t.Run("valid input returns nil", func(t *testing.T) {
		assert.NoError(t, valid.Validate())
	})

	t.Run("empty name returns error", func(t *testing.T) {
		s := valid
		s.Name = ""
		err := s.Validate()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "name is required")
	})

	t.Run("unsupported engine type returns error", func(t *testing.T) {
		s := valid
		s.EngineType = "unknown"
		err := s.Validate()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "unsupported engine type")
	})

	t.Run("zero tenant_id returns error", func(t *testing.T) {
		s := valid
		s.TenantID = 0
		err := s.Validate()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "tenant_id is required")
	})
}

func TestVectorStore_BeforeCreate(t *testing.T) {
	t.Run("generates UUID when ID is empty", func(t *testing.T) {
		v := &VectorStore{}
		err := v.BeforeCreate(&gorm.DB{})
		require.NoError(t, err)
		assert.NotEmpty(t, v.ID)
		assert.Len(t, v.ID, 36) // UUID format: 8-4-4-4-12
	})

	t.Run("preserves existing ID", func(t *testing.T) {
		v := &VectorStore{ID: "existing-id"}
		err := v.BeforeCreate(&gorm.DB{})
		require.NoError(t, err)
		assert.Equal(t, "existing-id", v.ID)
	})
}

func TestVectorStore_TableName(t *testing.T) {
	assert.Equal(t, "vector_stores", VectorStore{}.TableName())
}

func TestOptionalUint32(t *testing.T) {
	t.Run("zero returns nil", func(t *testing.T) {
		assert.Nil(t, OptionalUint32(0))
	})

	t.Run("negative returns nil", func(t *testing.T) {
		assert.Nil(t, OptionalUint32(-1))
		assert.Nil(t, OptionalUint32(-100))
	})

	t.Run("positive returns pointer to uint32", func(t *testing.T) {
		result := OptionalUint32(3)
		require.NotNil(t, result)
		assert.Equal(t, uint32(3), *result)
	})

	t.Run("large positive value", func(t *testing.T) {
		result := OptionalUint32(64)
		require.NotNil(t, result)
		assert.Equal(t, uint32(64), *result)
	})
}

// ---------------------------------------------------------------------------
// ValidateIndexConfig
// ---------------------------------------------------------------------------

func TestVectorStore_PostgresSqliteNotRegisterable(t *testing.T) {
	t.Run("Validate rejects postgres as DB store", func(t *testing.T) {
		v := &VectorStore{
			Name: "test", TenantID: 1,
			EngineType: RetrieverEngineType("postgres"),
		}
		err := v.Validate()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "unsupported engine type")
	})

	t.Run("Validate rejects sqlite as DB store", func(t *testing.T) {
		v := &VectorStore{
			Name: "test", TenantID: 1,
			EngineType: RetrieverEngineType("sqlite"),
		}
		err := v.Validate()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "unsupported engine type")
	})

	t.Run("GetVectorStoreTypes omits postgres and sqlite", func(t *testing.T) {
		listed := GetVectorStoreTypes()
		var got []string
		for _, info := range listed {
			got = append(got, info.Type)
		}
		assert.NotContains(t, got, string(RetrieverEngineType("postgres")),
			"postgres must not appear in the UI dropdown — env-store only")
		assert.NotContains(t, got, string(RetrieverEngineType("sqlite")),
			"sqlite must not appear in the UI dropdown — env-store only")
	})
}

func TestQdrantOnly(t *testing.T) {
	stores := BuildEnvVectorStores("", mockEnvLookup(nil))
	require.Len(t, stores, 1)
	require.Equal(t, QdrantRetrieverEngineType, stores[0].EngineType)
	require.Equal(t, "localhost:6334", stores[0].ConnectionConfig.GetEndpoint())
	require.Len(t, GetVectorStoreTypes(), 1)
	require.Nil(t, FindEnvVectorStore("postgres", mockEnvLookup(nil), "__env_postgres__"))
	require.Error(t, ValidateIndexConfig(IndexConfig{CollectionPrefix: "../invalid"}))
	require.Error(t, ValidateIndexConfig(IndexConfig{ShardNumber: -1}))
	require.Error(t, ValidateIndexConfig(IndexConfig{ReplicationFactor: 11}))
	require.NoError(t, ValidateIndexConfig(IndexConfig{CollectionPrefix: "parts_v2", ShardNumber: 2, ReplicationFactor: 1}))
}
func TestQdrantConfigRoundTrip(t *testing.T) {
	t.Setenv("SYSTEM_AES_KEY", "0123456789abcdef0123456789abcdef")
	c := ConnectionConfig{Host: "db", Port: 7443, APIKey: "private-key", UseTLS: true}
	data, err := c.Value()
	require.NoError(t, err)
	require.NotContains(t, string(data.([]byte)), c.APIKey)
	var got ConnectionConfig
	require.NoError(t, got.Scan(data))
	require.Equal(t, c, got)
	view := NewVectorStoreResponse(&VectorStore{ConnectionConfig: c}, StoreSourceUser, false)
	require.Equal(t, RedactedSecretPlaceholder, view.ConnectionConfig.APIKey)
}
