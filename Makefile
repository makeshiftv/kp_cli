VERSION := $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
# config lives in this checkout's .kp, baked in at build time so `make install` builds use it from anywhere
LDFLAGS := -s -w -X main.version=$(VERSION) -X 'main.configHome=$(CURDIR)/.kp'

.PHONY: build run test install clean dist release

build:
	go build -trimpath -ldflags "$(LDFLAGS)" -o kp .

# make run ARGS=~/vault.kdbx   (no ARGS = reopen last database)
run: build
	./kp $(ARGS)

test:
	go vet ./ && go test ./

install:
	go install -trimpath -ldflags "$(LDFLAGS)" .

clean:
	rm -rf kp dist

PLATFORMS := darwin/arm64 darwin/amd64 linux/amd64 linux/arm64 windows/amd64

# release binaries: no configHome baked in (it would embed this machine's path); they use <user config dir>/kp
dist:
	rm -rf dist
	for t in $(PLATFORMS); do os=$${t%/*}; arch=$${t#*/}; ext=; [ $$os = windows ] && ext=.exe; \
	  CGO_ENABLED=0 GOOS=$$os GOARCH=$$arch go build -trimpath -ldflags "-s -w -X main.version=$(VERSION)" -o dist/kp_$${os}_$${arch}$$ext . || exit 1; done

# needs a clean tree with HEAD tagged and pushed: git tag v0.6.0 && git push origin main v0.6.0 && make release
release: test
	@git describe --tags --exact-match >/dev/null 2>&1 && git diff --quiet HEAD || { echo "release: commit and tag HEAD first"; exit 1; }
	$(MAKE) dist
	gh release create $(VERSION) dist/* --generate-notes
