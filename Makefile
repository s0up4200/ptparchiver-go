VERSION ?= dev
COMMIT ?= $(shell git rev-parse --short HEAD 2>/dev/null)
DATE ?= $(shell TZ=UTC git log -1 --format=%cd --date=format-local:%Y-%m-%dT%H:%M:%SZ 2>/dev/null)
VERSION_PKG = github.com/s0up4200/ptparchiver-go/pkg/version

.PHONY: build
build:
	go build -ldflags "\
		-X $(VERSION_PKG).Version=$(VERSION) \
		-X $(VERSION_PKG).Commit=$(COMMIT) \
		-X $(VERSION_PKG).Date=$(DATE)" \
		-o ptparchiver ./cmd/ptparchiver

.PHONY: rig
rig:
	cd internal/rig && go test -tags rig -count=1 -timeout 20m
