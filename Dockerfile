FROM --platform=$BUILDPLATFORM node:24-bookworm-slim AS ui
WORKDIR /web
COPY web/package.json web/package-lock.json ./
RUN --mount=type=cache,target=/root/.npm npm ci --include=dev --ignore-scripts --no-audit --no-fund
COPY web/index.html web/vite.config.js ./
COPY web/src/ src/
RUN --network=none npm run build && test -s dist/index.html

FROM --platform=$BUILDPLATFORM golang:1.26-bookworm AS build
WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY Makefile ./
COPY api/ api/
RUN --network=none --mount=type=cache,target=/root/.cache/go-build make generate

COPY main.go ./
COPY app/ app/
COPY cmd/ cmd/
COPY web/embed.go web/
COPY --from=ui /web/dist/ web/dist/
ARG TARGETOS
ARG TARGETARCH
RUN --network=none --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -mod=readonly -trimpath -tags timetzdata -o /engine .

FROM scratch
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=build /engine /engine
USER 65532:65532
ENV HTTP_ADDR=:8080
EXPOSE 8080
ENTRYPOINT ["/engine"]
CMD ["serve"]
