# SPDX-License-Identifier: Apache-2.0
# 演示用 Go 服务镜像：多阶段构建，运行镜像不含编译工具链。
FROM golang:1.25-alpine AS build
WORKDIR /src
COPY go.mod ./
COPY main.go ./
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/demo-go .

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/demo-go /demo-go
USER 65532:65532
EXPOSE 8080
ENTRYPOINT ["/demo-go"]
