# Multi-stage build: React UI + Go backend -> one small image.
FROM node:22-alpine AS web
WORKDIR /web
COPY frontend/package*.json ./
RUN npm ci --no-audit --no-fund
COPY frontend/ ./
RUN npm run build

FROM golang:1.23-alpine AS api
WORKDIR /src
ENV GOTOOLCHAIN=local CGO_ENABLED=0
COPY backend/go.mod backend/go.sum ./
RUN go mod download
COPY backend/ ./
RUN go build -trimpath -ldflags="-s -w" -o /scada ./cmd/scada

FROM alpine:3.20
RUN apk add --no-cache ca-certificates tzdata postgresql16-client && adduser -D -H -u 1000 scada
WORKDIR /app
COPY --from=api /scada /app/scada
COPY --from=web /web/dist /app/web
COPY config/ /app/config/
USER scada
ENV LISTEN=:8090 WEB_DIR=/app/web PLANT_CONFIG=/app/config/plant.yaml
EXPOSE 8090
HEALTHCHECK --interval=30s --timeout=5s CMD wget -qO- http://127.0.0.1:8090/api/health >/dev/null || exit 1
ENTRYPOINT ["/app/scada", "-env", "/app/secrets.env"]
