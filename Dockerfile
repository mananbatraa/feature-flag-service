# syntax=docker/dockerfile:1

FROM node:22-alpine AS web
WORKDIR /web
COPY web/package.json web/package-lock.json ./
RUN npm ci --no-audit --no-fund
COPY web ./
# Type checking and tests run in CI; the image only needs the bundle.
RUN npx vite build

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
COPY --from=web /web/dist /srv/dashboard
ENV FFS_STATIC_DIR=/srv/dashboard
EXPOSE 8080
USER nonroot:nonroot
ENTRYPOINT ["/usr/local/bin/ffserver"]
