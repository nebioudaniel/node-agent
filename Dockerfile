# syntax=docker/dockerfile:1
# Coordinator image: static Go binary, non-root, distroless final stage.
# Build from the repository root:
#   docker build -t tc-coordinator .

FROM golang:1.26-alpine AS build
WORKDIR /src

# Dependency layer: only re-runs when go.mod/go.sum change.
COPY go.mod go.sum ./
RUN go mod download

COPY . .
# CGO is disabled so the binary is fully static and runs on distroless.
# -trimpath keeps host paths out of the binary; -s -w strips debug info.
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/coordinator ./cmd/coordinator \
 && CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/healthcheck ./deploy/healthcheck

# distroless static: no shell, no package manager, nonroot user (65532).
FROM gcr.io/distroless/static-debian12:nonroot

WORKDIR /app
COPY --from=build /out/coordinator /app/coordinator
COPY --from=build /out/healthcheck /app/healthcheck

# Models are mounted at runtime; nothing secret is copied into the image.
ENV TC_MODELS_DIR=/models
USER nonroot:nonroot
EXPOSE 9090

# No shell in this image, so the tiny helper does the HTTP probe.
HEALTHCHECK --interval=15s --timeout=3s --start-period=10s --retries=5 \
  CMD ["/app/healthcheck", "http://127.0.0.1:9090/healthz"]

ENTRYPOINT ["/app/coordinator"]
CMD ["-addr", ":9090"]
