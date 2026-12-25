.PHONY: up down test-unit test-web test-integration test-e2e test-all

GO_DOCKER := docker run --rm --network host -v $$(pwd)/apps/api:/src -v slotmatrix_gomodcache:/go/pkg/mod -w /src golang:1.23-alpine

up:
	docker compose up -d --build

down:
	docker compose down -v

test-unit:
	$(GO_DOCKER) sh -c "go vet ./... && go test -v -count=1 -coverprofile=/tmp/unit.cov ./internal/auth ./internal/engine ./internal/csvx ./internal/lock && go tool cover -func=/tmp/unit.cov | tail -n 1"

test-web:
	cd apps/web && npm test && npm run typecheck && npm run build

test-integration:
	docker compose up -d postgres redis
	@for i in $$(seq 1 30); do \
		if docker compose exec -T postgres pg_isready -U slotmatrix -d slotmatrix >/dev/null 2>&1 && \
		   docker compose exec -T redis redis-cli ping >/dev/null 2>&1; then break; fi; \
		sleep 0.5; \
	done
	docker run --rm --network host \
		-v $$(pwd)/apps/api:/src \
		-v slotmatrix_gomodcache:/go/pkg/mod \
		-w /src \
		-e SLOTMATRIX_TEST_DB_URL="postgres://slotmatrix:slotmatrix_dev@127.0.0.1:5440/slotmatrix?sslmode=disable" \
		-e SLOTMATRIX_TEST_REDIS_ADDR="127.0.0.1:6383" \
		golang:1.23-alpine \
		go test -v -count=1 ./internal/server

test-e2e:
	cd apps/web && npx playwright test --reporter=list

test-all: test-unit test-web test-integration
