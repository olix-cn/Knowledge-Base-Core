package container

import (
	"context"
	"fmt"
	"github.com/qdrant/go-client/qdrant"
	"google.golang.org/grpc"
	qdrantRepo "knowledge-base-core/internal/application/repository/retriever/qdrant"
	"knowledge-base-core/internal/application/service/retriever"
	"knowledge-base-core/internal/types"
	"knowledge-base-core/internal/types/interfaces"
	"knowledge-base-core/internal/utils"
	"net"
	"strconv"
	"strings"
)

func NewEngineFactory() interfaces.EngineFactory {
	return func(ctx context.Context, store types.VectorStore) (interfaces.RetrieveEngineService, error) {
		if store.EngineType != types.QdrantRetrieverEngineType || store.ConnectionConfig.Host == "" {
			return nil, fmt.Errorf("a qdrant host is required")
		}
		if err := validateRuntimeVectorStoreAddresses(store); err != nil {
			return nil, err
		}
		return createQdrantEngine(store)
	}
}
func validateRuntimeVectorStoreAddresses(store types.VectorStore) error {
	cc := store.ConnectionConfig
	check := func(label, endpoint string) error {
		endpoint = strings.TrimSpace(endpoint)
		if endpoint == "" {
			return nil
		}
		if err := utils.ValidateURLForSSRF(endpoint); err != nil {
			return fmt.Errorf("%s failed SSRF validation: %w", label, err)
		}
		return nil
	}

	switch store.EngineType {
	case types.QdrantRetrieverEngineType:
		endpoint := cc.Host
		if endpoint != "" && cc.Port != 0 {
			endpoint = net.JoinHostPort(strings.Trim(cc.Host, "[]"), strconv.Itoa(cc.Port))
		}
		return check("qdrant address", endpoint)
	default:
		return fmt.Errorf("vector store engine %q has no SSRF address policy", store.EngineType)
	}
}
func createQdrantEngine(store types.VectorStore) (interfaces.RetrieveEngineService, error) {
	cc := store.ConnectionConfig
	port := cc.Port
	if port == 0 {
		port = 6334
	}

	client, err := qdrant.NewClient(&qdrant.Config{
		Host:        cc.Host,
		Port:        port,
		APIKey:      cc.APIKey,
		UseTLS:      cc.UseTLS,
		GrpcOptions: []grpc.DialOption{grpc.WithContextDialer(utils.SSRFSafeGRPCDialer)},
	})
	if err != nil {
		return nil, fmt.Errorf("create qdrant client: %w", err)
	}
	repo := qdrantRepo.NewQdrantRetrieveEngineRepository(client, &store.IndexConfig)
	return retriever.NewKVHybridRetrieveEngine(repo, types.QdrantRetrieverEngineType), nil
}
