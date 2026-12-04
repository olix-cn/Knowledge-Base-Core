.PHONY: build build-prod test docker-build-all docker-build-app docker-build-docreader docker-run docker-stop anydoc-lib

BINARY_NAME := knowledge-base-core
GO_BUILD_TAGS ?=

build: build-prod

build-prod:
	CGO_ENABLED=1 go build -tags "$(GO_BUILD_TAGS)" \
		-ldflags="-w -s -X 'knowledge-base-core/internal/handler.Version=$${VERSION:-$$(cat VERSION)}' \
		-X 'knowledge-base-core/internal/handler.CommitID=$${COMMIT_ID:-unknown}' \
		-X 'knowledge-base-core/internal/handler.BuildTime=$${BUILD_TIME:-unknown}' \
		-X 'knowledge-base-core/internal/handler.GoVersion=$${GO_VERSION:-unknown}' \
		-X 'google.golang.org/protobuf/reflect/protoregistry.conflictPolicy=warn'" \
		-o $(BINARY_NAME) ./cmd/server

test:
	CGO_ENABLED=1 GOLANG_PROTOBUF_REGISTRATION_CONFLICT=warn go test ./...

.env:
	cp .env.example .env

docker-build-all: .env
	docker compose build app docreader

docker-build-app: .env
	docker compose build app

docker-build-docreader: .env
	docker compose build docreader

docker-run: .env
	docker compose up -d --no-build --wait

docker-stop: .env
	docker compose stop

anydoc-lib:
	./scripts/build-anydoc-lib.sh
