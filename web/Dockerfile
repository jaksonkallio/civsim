# The stats backend and site as a small image: one static binary on a minimal base. CI publishes it
# to ghcr.io/jaksonkallio/realmkeeper-web; see the root README for running it with Docker Compose.

FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /realmkeeper-web .

# Distroless: no shell or package manager, just CA certificates (for webhooks over HTTPS) and a
# non-root user. Time zones are compiled into the binary.
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /realmkeeper-web /realmkeeper-web
EXPOSE 8080
ENTRYPOINT ["/realmkeeper-web"]
