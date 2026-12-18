VERSION := $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
# config lives in this checkout's .kp, baked in at build time so `make install` builds use it from anywhere
LDFLAGS := -s -w -X main.version=$(VERSION) -X 'main.configHome=$(CURDIR)/.kp'

.PHONY: build run test install clean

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
	rm -f kp
