FROM node:26.15.0-alpine AS builder_node_js_cache
ADD ui/package.json ui/package-lock.json /app/
WORKDIR /app
RUN npm ci --no-audit --no-fund

FROM node:26.15.0-alpine AS builder_node_js
ADD ui /app
WORKDIR /app
COPY --from=builder_node_js_cache /app/node_modules /app/node_modules
RUN npm run build \
    && chmod -R 650 /app/dist

FROM golang:1.27.5-alpine AS builder_golang
ADD backend /app
WORKDIR /app
COPY --from=builder_node_js /app/dist /app/embed/ui

RUN go mod download
RUN go build -o als && \
    chmod +x als

FROM alpine:3.25.1 AS builder_env
WORKDIR /app
ADD scripts /app
RUN sh /app/install-software.sh
RUN apk add --no-cache \
    iperf iperf3 \
    mtr \
    traceroute \
    iputils
RUN rm -rf /app

FROM alpine:3.25.1
LABEL maintainer="upbeat-backbone-bose <pnlife@gmail.com>"
LABEL org.opencontainers.image.source="https://github.com/upbeat-backbone-bose/als"
LABEL org.opencontainers.image.description="Another Looking-glass Server"

COPY --from=builder_env / /
COPY --from=builder_golang /app/als/als /bin/als
RUN chmod +x /bin/als

RUN apk upgrade --no-cache && \
    apk add --no-cache --repository=https://dl-cdn.alpinelinux.org/alpine/edge/main "busybox>=1.37.0-r31" && \
    rm -rf /var/cache/apk/*

HEALTHCHECK --interval=30s --timeout=5s --start-period=5s --retries=3 \
    CMD wget --no-verbose --tries=1 --spider http://localhost:80 || exit 1

EXPOSE 80

CMD ["als"]
