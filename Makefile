# SPDX-License-Identifier: Apache-2.0

SHELL := /bin/bash
VERSION ?= $(shell cat VERSION)
COMMIT ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo dev)
LDFLAGS := -s -w -X main.version=$(VERSION) -X main.commit=$(COMMIT)
BINARY := bin/fast-cicd
RUNNER_BINARY := bin/fast-cicd-runner
CHART := deploy/helm/fast-cicd
PACKAGE := dist/fast-cicd-m4.zip

.PHONY: help build build-runner test test-integration vet fmt fmt-check run migrate docker-build docker-build-runner helm-lint helm-template kustomize-build check-spdx install-check release-check ship release-snapshot package clean

help:
	@echo "make build            构建控制面二进制到 $(BINARY)"
	@echo "make build-runner     构建 Runner 二进制到 $(RUNNER_BINARY)"
	@echo "make test             运行单元测试"
	@echo "make test-integration 运行 PostgreSQL 集成测试（需 TEST_DATABASE_URL）"
	@echo "make vet fmt-check    静态检查"
	@echo "make run              本地启动（需环境变量，见 README）"
	@echo "make migrate          执行数据库迁移（需 FAST_CICD_DATABASE_URL）"
	@echo "make docker-build     构建控制面镜像"
	@echo "make docker-build-runner 构建 Runner 镜像"
	@echo "make helm-lint        校验 Helm chart"
	@echo "make kustomize-build  渲染 kustomize 清单"
	@echo "make check-spdx       校验源文件 SPDX 头"
	@echo "make release-check    发布前自动检查（版本/测试/清单/SPDX/gitleaks）"
	@echo "make ship             使用 K3s 部署的 fast-cicd 服务构建自身镜像并 Helm 原子升级"
	@echo "make release-snapshot 生成快照二进制与 SBOM（需 goreleaser + syft）"
	@echo "make package          打包 $(PACKAGE)"

build:
	CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o $(BINARY) ./cmd/fast-cicd

build-runner:
	CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o $(RUNNER_BINARY) ./cmd/runner

test:
	go test ./...

test-integration:
	@test -n "$(TEST_DATABASE_URL)" || (echo "TEST_DATABASE_URL 未设置" && exit 1)
	TEST_DATABASE_URL="$(TEST_DATABASE_URL)" go test ./internal/store/postgres -v

vet:
	go vet ./...

fmt:
	gofmt -w .

fmt-check:
	@out=$$(gofmt -l .); if [ -n "$$out" ]; then echo "需要 gofmt: $$out"; exit 1; fi

run:
	go run -ldflags "$(LDFLAGS)" ./cmd/fast-cicd serve

migrate:
	go run ./cmd/fast-cicd migrate

docker-build:
	docker build -t fast-cicd:$(VERSION) --build-arg VERSION=$(VERSION) --build-arg COMMIT=$(COMMIT) .

docker-build-runner:
	docker build -f Dockerfile.runner -t fast-cicd-runner:$(VERSION) --build-arg VERSION=$(VERSION) --build-arg COMMIT=$(COMMIT) .

helm-lint:
	helm lint $(CHART)

helm-template:
	helm template fast-cicd $(CHART) --namespace fast-cicd >/dev/null

kustomize-build:
	kubectl kustomize deploy/kustomize >/dev/null

check-spdx:
	bash scripts/check-spdx.sh

install-check:
	bash scripts/install-check.sh

release-check:
	bash scripts/release-check.sh

ship:
	bash scripts/ship.sh

release-snapshot:
	goreleaser release --snapshot --clean

package: check-spdx
	mkdir -p dist
	rm -f $(PACKAGE)
	cd .. && zip -qr fast-cicd/$(PACKAGE) fast-cicd \
		-x 'fast-cicd/bin/*' -x 'fast-cicd/dist/*' -x 'fast-cicd/.git/*' \
		-x 'fast-cicd/.devdb/*' -x 'fast-cicd/.uploads/*'
	@echo "created $(PACKAGE)"

clean:
	rm -rf bin dist
