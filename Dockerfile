# syntax=docker/dockerfile:1
FROM --platform=$BUILDPLATFORM golang:1.26.3 AS build
WORKDIR /src
ENV CGO_ENABLED=0 GOTOOLCHAIN=local GOSUMDB=sum.golang.org
COPY go.mod go.sum ./
COPY cmd/ ./cmd/
COPY internal/ ./internal/
ARG TARGETOS
ARG TARGETARCH
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    GOOS=$TARGETOS GOARCH=$TARGETARCH go build -mod=readonly -trimpath -ldflags='-s -w' -o /bin/downplus-daemon ./cmd/daemon && \
    GOOS=$TARGETOS GOARCH=$TARGETARCH go build -mod=readonly -trimpath -ldflags='-s -w' -o /bin/downplus-cli ./cmd/cli && \
    install -d -m 0700 -o 10001 -g 10001 /volumes/data /volumes/downloads

FROM scratch
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=build /bin/downplus-daemon /bin/downplus-cli /bin/
COPY --from=build --chown=10001:10001 /volumes/ /
USER 10001:10001
VOLUME ["/data", "/downloads"]
EXPOSE 17890/tcp
ENTRYPOINT ["/bin/downplus-daemon"]
CMD ["-data-dir", "/data", "-downloads", "/downloads"]
