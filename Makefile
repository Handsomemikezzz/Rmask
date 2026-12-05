WAILS ?= $(shell go env GOPATH)/bin/wails

.PHONY: test fuzz dev app clean test-gateway fuzz-stream gateway

test:            ## core + app tests
	cd core && go test ./...
	cd app && go test ./...
	cd app && go test -tags rmaskdev ./...

fuzz:            ## fuzz the mask/restore round trip for 60s
	cd core && go test ./engine -run '^$$' -fuzz FuzzRoundTrip -fuzztime 60s

test-gateway:    ## gateway tests with the race detector (Redis tests need redis-server ≥ 7.4)
	cd gateway && go test -race ./...

fuzz-stream:     ## fuzz bounded streaming restore against the whole-text oracle for 60s
	cd core && go test ./engine -run '^$$' -fuzz FuzzStreamRestore -fuzztime 60s

gateway:         ## gateway binary → gateway/build/rmask-gateway
	cd gateway && go build -o build/rmask-gateway ./cmd/rmask-gateway

dev:             ## UI development (in-memory key, separate Rmask-dev data folder)
	cd app && $(WAILS) dev -tags rmaskdev

app: test        ## universal macOS app → app/build/bin/Rmask.app
	cd app && $(WAILS) build -clean -trimpath -platform darwin/universal

clean:
	rm -rf app/build/bin app/frontend/dist/assets gateway/build
