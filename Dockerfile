FROM node:24-bookworm-slim AS frontend
WORKDIR /src/web
COPY web/package*.json ./
RUN npm ci
COPY web/ ./
RUN npm run build

FROM golang:1.25-bookworm AS backend
WORKDIR /src
ENV CGO_ENABLED=0
COPY go.mod go.sum ./
RUN go mod download
COPY main.go ./
COPY internal/ ./internal/
RUN --mount=type=cache,target=/root/.cache/go-build \
    GOGC=25 GOMEMLIMIT=650MiB go build -p=1 -trimpath -ldflags="-s -w" -o /out/lan-drop .

FROM debian:bookworm-slim
WORKDIR /app
COPY --from=backend /out/lan-drop /app/lan-drop
COPY --from=frontend /src/web/dist /app/web
ENV DATA_DIR=/data WEB_DIR=/app/web PORT=8090
EXPOSE 8090
ENTRYPOINT ["/app/lan-drop"]
