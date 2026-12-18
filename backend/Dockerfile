# EasyVege API: production image (used by Render; see /render.yaml).
#
#   docker build -t easyvege-api ./backend
#   docker run -p 8080:8080 -e DB_URL=... -e ALLOWED_ORIGINS=... easyvege-api
#
# Stage 1 compiles a static binary; stage 2 is a ~2 MB distroless base with CA
# certificates (needed for TLS to Supabase and Telegram) and no shell, running as
# a non-root user. Final image is about 20 MB.

# ---- build ----
FROM golang:1.25-alpine AS build
WORKDIR /src

# Dependencies first, so they are cached until go.mod/go.sum change.
COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/easyvege-api ./cmd/api

# ---- run ----
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/easyvege-api /easyvege-api

# Render injects PORT (10000 by default); config falls back to 8080 locally.
ENV PORT=8080
EXPOSE 8080
USER nonroot:nonroot
ENTRYPOINT ["/easyvege-api"]
