# Builds trapbench from source, with flytrap from its published image.
#   docker build -f deploy/docker/Dockerfile -t trapbench .
#   docker run --rm -v "$PWD/results:/results" trapbench run --runs 1 --out /results
ARG FLYTRAP_IMAGE=ghcr.io/safenow-ai/flytrap:0.1.0
FROM ${FLYTRAP_IMAGE} AS flytrap

FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG VERSION=dev
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X github.com/safenow-ai/trapbench/internal/version.Version=${VERSION}" \
      -o /out/trapbench ./cmd/trapbench && mkdir -p /out/results

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/trapbench /usr/local/bin/trapbench
COPY --from=flytrap /usr/local/bin/flytrap /usr/local/bin/flytrap
COPY --from=build --chown=65532:65532 /out/results /results
WORKDIR /results
USER nonroot
ENTRYPOINT ["/usr/local/bin/trapbench"]
CMD ["run", "--out", "/results"]
