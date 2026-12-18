WAILS ?= $(shell go env GOPATH)/bin/wails

.PHONY: test fuzz dev app clean test-llm test-gateway fuzz-stream gateway test-local local

test:            ## core + app tests
	cd core && go test ./...
	cd app && go test ./...
	cd app && go test -tags rmaskdev ./...

fuzz:            ## fuzz the mask/restore round trip for 60s
	cd core && go test ./engine -run '^$$' -fuzz FuzzRoundTrip -fuzztime 60s

test-llm:        ## reusable LLM filter library tests with the race detector (stdlib only, no Redis)
	cd llm && go test -race ./...

test-gateway:    ## gateway tests with the race detector (Redis tests need redis-server ≥ 7.4)
	cd gateway && go test -race ./...

fuzz-stream:     ## fuzz bounded streaming restore against the whole-text oracle for 60s
	cd core && go test ./engine -run '^$$' -fuzz FuzzStreamRestore -fuzztime 60s

gateway:         ## gateway binary → gateway/build/rmask-gateway
	cd gateway && go build -o build/rmask-gateway ./cmd/rmask-gateway

test-local:      ## local service tests with the race detector (stdlib only)
	cd local && go test -race ./...

local:           ## local service CLI → local/build/rmask
	cd local && go build -trimpath -o build/rmask ./cmd/rmask

dev:             ## UI development (file keys and data in the separate Rmask-dev folder)
	cd app && $(WAILS) dev -tags rmaskdev

app: test        ## universal macOS app → app/build/bin/Rmask.app
	cd app && $(WAILS) build -clean -trimpath -platform darwin/universal

clean:
	rm -rf app/build/bin app/frontend/dist/assets gateway/build local/build
