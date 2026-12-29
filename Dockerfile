FROM node:26-alpine AS frontend
WORKDIR /app/frontend
COPY frontend/package.json frontend/package-lock.json ./
RUN npm ci
COPY frontend/ .
RUN npm run build

FROM golang:1.27-alpine AS backend
ARG VERSION=dev
RUN apk add --no-cache git
WORKDIR /app/backend
COPY backend/go.mod backend/go.sum ./
RUN go mod download
COPY backend/ .
COPY --from=frontend /app/frontend/dist ../frontend/dist
RUN CGO_ENABLED=0 go build \
    -ldflags="-X github.com/senddock/senddock/internal/version.Version=${VERSION}" \
    -o /senddock cmd/server/main.go
RUN CGO_ENABLED=0 go build \
    -ldflags="-X github.com/senddock/senddock/internal/version.Version=${VERSION}" \
    -o /senddock-cli ./cmd/senddock-cli
RUN CGO_ENABLED=0 go install \
    -tags "no_clickhouse no_libsql no_mssql no_mysql no_sqlite3 no_vertica no_ydb" \
    -ldflags="-s -w" \
    github.com/pressly/goose/v3/cmd/goose@v3.30.2

FROM alpine:3.24
RUN apk upgrade --no-cache && apk add --no-cache ca-certificates wget
WORKDIR /app
COPY --from=backend /senddock .
COPY --from=backend /senddock-cli /usr/local/bin/senddock-cli
COPY --from=backend /go/bin/goose /usr/local/bin/goose
COPY --from=backend /app/frontend/dist ./frontend/dist
COPY backend/migrations ./migrations
COPY entrypoint.sh .
RUN sed -i 's/\r$//' entrypoint.sh && chmod +x entrypoint.sh
ENV FRONTEND_DIST_PATH=./frontend/dist
EXPOSE 8080
HEALTHCHECK --interval=30s --timeout=10s --start-period=30s --retries=5 \
    CMD wget -qO- http://localhost:8080/health || exit 1
CMD ["./entrypoint.sh"]
