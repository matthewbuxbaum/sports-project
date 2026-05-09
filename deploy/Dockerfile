# syntax=docker/dockerfile:1.7

# ---------- 1. Build the Tailwind CSS bundle ----------
FROM node:20-alpine AS web
WORKDIR /web
COPY web/package.json web/package-lock.json* ./
RUN npm ci --no-audit --no-fund || npm install --no-audit --no-fund
COPY web/ ./
RUN npm run build:css

# ---------- 2. Build the Go binaries ----------
FROM golang:1.22-alpine AS gobuild
WORKDIR /src
RUN apk add --no-cache git
COPY go.mod go.sum* ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/server ./cmd/server
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/worker ./cmd/worker

# ---------- 3. Minimal runtime image ----------
FROM gcr.io/distroless/static:nonroot
WORKDIR /app
COPY --from=gobuild /out/server /app/server
COPY --from=gobuild /out/worker /app/worker
COPY --from=web /web /app/web
COPY config /app/config
COPY prompts /app/prompts
COPY testdata /app/testdata
USER nonroot:nonroot
ENV PORT=8080
EXPOSE 8080
ENTRYPOINT ["/app/server"]
