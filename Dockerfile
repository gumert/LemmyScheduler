ARG GO_IMAGE=golang:1.26.10-alpine3.22
ARG NODE_IMAGE=node:22.23.4-alpine3.22

FROM --platform=$BUILDPLATFORM ${GO_IMAGE} AS backend-build
WORKDIR /src

COPY backend/go.mod backend/go.sum ./
RUN go mod download
COPY backend/ ./

ARG TARGETOS
ARG TARGETARCH
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} \
    go build -trimpath -ldflags="-s -w" -o /out/lemmy-scheduler ./cmd/server

FROM --platform=$TARGETPLATFORM alpine:3.22 AS backend
RUN apk add --no-cache ca-certificates tzdata wget \
    && addgroup -S -g 10001 app \
    && adduser -S -D -H -u 10001 -G app app
COPY --from=backend-build --chown=10001:10001 /out/lemmy-scheduler /usr/local/bin/lemmy-scheduler
USER 10001:10001
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/lemmy-scheduler"]

FROM --platform=$TARGETPLATFORM ${NODE_IMAGE} AS frontend-deps
WORKDIR /app
RUN apk add --no-cache libc6-compat \
    && npm install --global pnpm@11.27.0
COPY frontend/package.json frontend/pnpm-lock.yaml ./
RUN pnpm install --frozen-lockfile

FROM frontend-deps AS frontend-build
COPY frontend/ ./
ENV NEXT_TELEMETRY_DISABLED=1
RUN pnpm build

FROM --platform=$TARGETPLATFORM ${NODE_IMAGE} AS frontend
WORKDIR /app
ENV NODE_ENV=production \
    HOSTNAME=0.0.0.0 \
    PORT=3000
RUN apk add --no-cache libc6-compat
COPY --from=frontend-build --chown=node:node /app/.next/standalone ./
COPY --from=frontend-build --chown=node:node /app/.next/static ./.next/static
USER node
EXPOSE 3000
CMD ["node", "server.js"]
