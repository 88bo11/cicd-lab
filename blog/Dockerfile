# 多阶段构建：编译在一个临时容器里，最终镜像只有一个二进制 + 一个配置目录
#   docker build -t blog .
#   docker run -d --name blog -p 8080:8080 \
#     -e BLOG_SECRET=$(openssl rand -hex 32) \
#     -e BLOG_OWNER_EMAIL=you@example.com \
#     -v blog-data:/app/data -v $(pwd)/config.yaml:/app/config.yaml:ro blog

FROM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
# CGO_ENABLED=0 → 纯静态二进制，SQLite 用的是纯 Go 实现，scratch 里也能跑
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /blog .

FROM alpine:3.20
RUN addgroup -S blog && adduser -S blog -G blog && apk add --no-cache ca-certificates tzdata \
    && cp /usr/share/zoneinfo/Asia/Shanghai /etc/localtime && echo "Asia/Shanghai" > /etc/timezone
WORKDIR /app
COPY --from=build /blog /app/blog
RUN mkdir -p /app/data/uploads && chown -R blog:blog /app
USER blog
ENV GOMEMLIMIT=300MiB GOMAXPROCS=2 BLOG_ADDR=:8080 BLOG_DB_PATH=/app/data/blog.db
EXPOSE 8080
VOLUME ["/app/data"]
HEALTHCHECK --interval=30s --timeout=3s CMD wget -qO- http://127.0.0.1:8080/healthz || exit 1
ENTRYPOINT ["/app/blog", "-config", "/app/config.yaml"]
