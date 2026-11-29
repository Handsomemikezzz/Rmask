WAILS ?= $(shell go env GOPATH)/bin/wails

.PHONY: test fuzz dev app clean

test:            ## core + app tests
	cd core && go test ./...
	cd app && go test ./...
	cd app && go test -tags rmaskdev ./...

fuzz:            ## fuzz the mask/restore round trip for 60s
	cd core && go test ./engine -run '^$$' -fuzz FuzzRoundTrip -fuzztime 60s

dev:             ## UI development (in-memory key, separate Rmask-dev data folder)
	cd app && $(WAILS) dev -tags rmaskdev

app: test        ## universal macOS app → app/build/bin/Rmask.app
	cd app && $(WAILS) build -clean -trimpath -platform darwin/universal

clean:
	rm -rf app/build/bin app/frontend/dist/assets
