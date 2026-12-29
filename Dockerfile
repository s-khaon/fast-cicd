# SPDX-License-Identifier: Apache-2.0
# syntax=docker/dockerfile:1

FROM --platform=$BUILDPLATFORM golang:1.25-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
# 平台会注入 GOPROXY 构建参数；显式声明后 RUN 才能读到并避免走默认 proxy.golang.org。
ARG GOPROXY=https://goproxy.cn,direct
RUN go mod download
COPY . .
ARG VERSION=0.1.55
ARG COMMIT=dev
ARG TARGETOS=linux
ARG TARGETARCH
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build -trimpath \
    -ldflags="-s -w -X main.version=${VERSION} -X main.commit=${COMMIT}" \
    -o /out/fast-cicd ./cmd/fast-cicd

# 运行阶段使用 Docker Hub 的 alpine（可走 registry mirror），避免 gcr.io 在受限网络下无法拉取。
FROM docker.io/library/alpine:3.21
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=build /out/fast-cicd /fast-cicd
USER 65532:65532
EXPOSE 8080
ENTRYPOINT ["/fast-cicd"]
CMD ["serve"]
