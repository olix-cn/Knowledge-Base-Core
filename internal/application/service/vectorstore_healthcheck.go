package service

import (
	"context"
	"fmt"
	"time"

	"github.com/qdrant/go-client/qdrant"
	"google.golang.org/grpc"
	"knowledge-base-core/internal/errors"
	"knowledge-base-core/internal/logger"
	"knowledge-base-core/internal/types"
	secutils "knowledge-base-core/internal/utils"
)

const connectionTestTimeout = 10 * time.Second

// TestConnection tests connectivity to a vector database.
// Returns the detected server version on success (e.g., "7.10.1"), empty string if unknown.
func (s *vectorStoreService) TestConnection(
	ctx context.Context,
	engineType types.RetrieverEngineType,
	config types.ConnectionConfig,
) (string, error) {
	switch engineType {
	case types.QdrantRetrieverEngineType:
		return testQdrantConnection(ctx, config)
	default:
		return "", errors.NewBadRequestError(
			fmt.Sprintf("connection test not supported for engine type: %s", engineType))
	}
}
func testQdrantConnection(ctx context.Context, config types.ConnectionConfig) (string, error) {
	testCtx, cancel := context.WithTimeout(ctx, connectionTestTimeout)
	defer cancel()

	port := config.Port
	if port == 0 {
		port = 6334
	}

	client, err := qdrant.NewClient(&qdrant.Config{
		Host:   config.Host,
		Port:   port,
		APIKey: config.APIKey,
		UseTLS: config.UseTLS,
		GrpcOptions: []grpc.DialOption{
			grpc.WithContextDialer(secutils.SSRFSafeGRPCDialer),
		},
	})
	if err != nil {
		return "", errors.NewBadRequestError("failed to create qdrant client: invalid configuration")
	}
	defer client.Close()

	result, err := client.HealthCheck(testCtx)
	if err != nil {
		logger.Warnf(ctx, "Qdrant connection test failed: %v", err)
		return "", errors.NewBadRequestError("failed to connect to qdrant: connection refused or authentication failed")
	}

	return result.GetVersion(), nil
}
