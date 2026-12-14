GO      ?= go
BIN_DIR := bin

.PHONY: all check build vet test fmt fmt-check arch lint clean

all: check

# check: 本地提交前的最小门禁：格式、构建、vet、依赖方向、单测。
check: fmt-check build vet arch test

# build: 构建三个二进制到 bin/。
build:
	@mkdir -p $(BIN_DIR)
	$(GO) build -trimpath -o $(BIN_DIR)/ ./cmd/...

vet:
	$(GO) vet ./...

test:
	$(GO) test ./...

fmt:
	gofmt -w .

fmt-check:
	@out="$$(gofmt -l .)"; \
	if [ -n "$$out" ]; then echo "以下文件需要 gofmt:"; echo "$$out"; exit 1; fi

# arch: 校验包依赖方向（拆解文档 §2.4）。
arch:
	./scripts/check-imports.sh

# lint: 需要本地安装 golangci-lint（CI 会自动安装）。
lint:
	golangci-lint run

clean:
	rm -rf $(BIN_DIR)
