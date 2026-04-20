ARG GO_VERSION=1.24

FROM golang:${GO_VERSION} AS build

WORKDIR /workspace
COPY go.mod go.sum ./
RUN go mod download

COPY cmd/ cmd/
COPY pkg/ pkg/

RUN CGO_ENABLED=0 GOOS=linux go build -a -o /out/virtual-node-provider ./cmd

FROM gcr.io/distroless/static:nonroot
WORKDIR /
COPY --from=build /out/virtual-node-provider /virtual-node-provider
USER 65532:65532
ENTRYPOINT ["/virtual-node-provider"]
