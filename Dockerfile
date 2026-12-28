# SPDX-License-Identifier: Apache-2.0
# syntax=docker/dockerfile:1

FROM --platform=$BUILDPLATFORM golang:1.25-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
# 平台会注入 GOPROXY 构建参数；显式声明后 RUN 才能读到并避免走默认 proxy.golang.org。
ARG GOPROXY=https://goproxy.cn,direct
RUN go mod download
COPY . .
ARG VERSION=0.1.46
ARG COMMIT=dev
ARG TARGETOS=linux
ARG TARGETARCH
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build -trimpath \
    -ldflags="-s -w -X main.version=${VERSION} -X main.commit=${COMMIT}" \
    -o /out/fast-cicd ./cmd/fast-cicd

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/fast-cicd /fast-cicd
USER 65532:65532
EXPOSE 8080
ENTRYPOINT ["/fast-cicd"]
CMD ["serve"]
