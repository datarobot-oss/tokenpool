ARG GO_VERSION=1.24

FROM golang:${GO_VERSION} AS build

WORKDIR /app
COPY go.mod go.sum ./
RUN go mod download

COPY *.go ./

RUN CGO_ENABLED=0 GOOS=linux go build -a -o /out/litellm-config-manager .

FROM gcr.io/distroless/static:nonroot
WORKDIR /
COPY --from=build /out/litellm-config-manager /litellm-config-manager
EXPOSE 8081
USER 65532:65532
ENTRYPOINT ["/litellm-config-manager"]
