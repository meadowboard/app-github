# The GitHub app as a container image. Build from the repository root:
#
#   docker build --build-arg VERSION=1.0.0 -t meadowboard-github .
#
# The image runs the app as an unprivileged user on port 8080. Settings come
# from the environment (see the README); without MEADOWBOARD_CLIENT_ID it
# only serves its manifest, so it can be installed first.

# The build stage runs on the builder's own platform and cross-compiles, so
# multi-platform images build without emulation.
FROM --platform=$BUILDPLATFORM golang:1.27 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG VERSION=0.0.0-dev
ARG TARGETOS TARGETARCH
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/meadowboard-github ./cmd/meadowboard-github

FROM gcr.io/distroless/static-debian13:nonroot
COPY --from=build /out/meadowboard-github /usr/local/bin/meadowboard-github
USER nonroot:nonroot
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/meadowboard-github"]
