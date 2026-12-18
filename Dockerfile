# syntax=docker/dockerfile:1

FROM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY eval ./eval
COPY internal ./internal
COPY cmd ./cmd
COPY sdk/go ./sdk/go
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/ffserver ./cmd/ffserver

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/ffserver /usr/local/bin/ffserver
EXPOSE 8080
USER nonroot:nonroot
ENTRYPOINT ["/usr/local/bin/ffserver"]
