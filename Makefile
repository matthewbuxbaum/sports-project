.PHONY: help server worker worker-mock css css-watch tidy fmt vet test build clean

help:
	@echo "Common targets:"
	@echo "  make server         - run API server locally"
	@echo "  make worker         - run worker once"
	@echo "  make worker-mock    - run worker once with mock Odds API data (no quota cost)"
	@echo "  make css            - one-shot tailwind build"
	@echo "  make css-watch      - tailwind watch mode"
	@echo "  make tidy           - go mod tidy"
	@echo "  make fmt vet test   - standard Go checks"
	@echo "  make build          - build server + worker binaries"

server:
	go run ./cmd/server

worker:
	go run ./cmd/worker --once

worker-mock:
	go run ./cmd/worker --once --mock

css:
	cd web && npm run build:css

css-watch:
	cd web && npm run watch:css

tidy:
	go mod tidy

fmt:
	gofmt -s -w .

vet:
	go vet ./...

test:
	go test ./... -count=1

build:
	mkdir -p bin
	go build -o bin/server ./cmd/server
	go build -o bin/worker ./cmd/worker

clean:
	rm -rf bin web/dist/css/*.css
