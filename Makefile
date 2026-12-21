.PHONY: run build test test-integration lint generate install-tools migrate migrate-up migrate-down

BINARY := bin/trip-service
OPENAPI_SPEC := contracts/openapi/trip-service.openapi.yaml
COVERPROFILE := coverage.out

run:
	go run ./cmd/trip-service

build:
	mkdir -p bin
	go build -o $(BINARY) ./cmd/trip-service

test:
	go test ./... -race
	go test ./internal/usecase/... ./internal/domain/... -race -coverprofile=$(COVERPROFILE) -covermode=atomic
	go tool cover -func=$(COVERPROFILE) | tail -1

test-integration:
	go test ./... -tags=integration -race -count=1

lint:
	go run ./scripts/check-function-style
	golangci-lint run

install-tools:
	go get -tool github.com/oapi-codegen/oapi-codegen/v2/cmd/oapi-codegen
	go get -tool go.uber.org/mock/mockgen

generate:
	mkdir -p bin
	go build -o bin/protoc-gen-go google.golang.org/protobuf/cmd/protoc-gen-go
	go build -o bin/protoc-gen-go-grpc google.golang.org/grpc/cmd/protoc-gen-go-grpc
	PATH="$(CURDIR)/bin:$$PATH" protoc -I contracts/proto \
		--go_out=internal/generated --go_opt=paths=source_relative \
		--go_opt=Mtrip/v1/trip_service.proto=github.com/n1ckerr0r/avito-labs/internal/generated/trip/v1 \
		--go_opt=Mpush/v1/push.proto=github.com/n1ckerr0r/avito-labs/internal/generated/push/v1 \
		--go-grpc_out=internal/generated --go-grpc_opt=paths=source_relative \
		--go-grpc_opt=Mtrip/v1/trip_service.proto=github.com/n1ckerr0r/avito-labs/internal/generated/trip/v1 \
		--go-grpc_opt=Mpush/v1/push.proto=github.com/n1ckerr0r/avito-labs/internal/generated/push/v1 \
		contracts/proto/trip/v1/trip_service.proto contracts/proto/push/v1/push.proto
	go tool oapi-codegen \
		-generate types,chi-server \
		-package api \
		-o internal/generated/api.gen.go \
		$(OPENAPI_SPEC)
	go generate ./...

migrate-up:
	goose -dir migrations postgres "$(DATABASE_URL)" up

migrate: migrate-up

migrate-down:
	goose -dir migrations postgres "$(DATABASE_URL)" down
