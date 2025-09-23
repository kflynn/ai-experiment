FROM alpine:latest
RUN apk --no-cache add ca-certificates
WORKDIR /root/

COPY ai-proxy .

EXPOSE 8080

CMD ["./ai-proxy"]
