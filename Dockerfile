# SPDX-License-Identifier: Apache-2.0
# syntax=docker/dockerfile:1

FROM --platform=$BUILDPLATFORM golang:1.25-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG VERSION=0.1.17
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
