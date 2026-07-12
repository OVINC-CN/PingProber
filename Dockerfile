FROM golang:1.26-alpine AS build

WORKDIR /src
COPY go.mod go.sum ./
RUN GOTOOLCHAIN=local go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=linux GOTOOLCHAIN=local go build \
    -trimpath -ldflags="-s -w" -o /out/pingprober ./cmd/pingprober

FROM scratch

USER 65532:65532
COPY --from=build /out/pingprober /pingprober

EXPOSE 9115
ENTRYPOINT ["/pingprober"]
CMD ["--config", "/etc/pingprober/config.yaml"]
