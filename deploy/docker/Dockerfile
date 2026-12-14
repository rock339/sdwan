# 三合一镜像：同一镜像内包含 agent/control/relay，由 compose 指定 command。
FROM golang:1.22-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG VERSION=dev
ARG COMMIT=unknown
ARG DATE=unknown
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w \
    -X sdwan/internal/version.Version=${VERSION} \
    -X sdwan/internal/version.Commit=${COMMIT} \
    -X sdwan/internal/version.Date=${DATE}" -o /out/ ./cmd/...

FROM alpine:3.20
RUN apk add --no-cache iproute2 iptables ca-certificates curl
COPY --from=build /out/agent /out/control /out/relay /usr/local/bin/
COPY web /usr/local/share/sdwan/web
ENTRYPOINT ["/usr/local/bin/agent"]
