# 使用经核验的原站媒体运行环境，构建时无外网依赖。
FROM gowvp:amd64
WORKDIR /opt/media/bin
RUN mv www www-v1335 && mkdir www
COPY gowvp ./gowvp
COPY dist/ ./www/
CMD ["./gowvp"]
