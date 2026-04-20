ARG GO_VERSION=1.24

FROM golang:${GO_VERSION} AS build

WORKDIR /workspace
COPY go.mod go.sum ./
RUN go mod download

COPY *.go ./

RUN CGO_ENABLED=0 GOOS=linux go build -a -o /out/tokenpool-auth-service .

FROM gcr.io/distroless/static:nonroot
WORKDIR /
COPY --from=build /out/tokenpool-auth-service /tokenpool-auth-service
EXPOSE 8080
USER 65532:65532
ENTRYPOINT ["/tokenpool-auth-service"]
