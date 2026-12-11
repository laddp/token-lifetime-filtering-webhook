# Multi-stage build for the token-lifetime webhook.
FROM docker.io/library/golang:1.26.12 AS builder
ENV GOTOOLCHAIN=local
WORKDIR /workspace
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -o token-lifetime-webhook ./cmd/webhook

FROM gcr.io/distroless/static:nonroot
WORKDIR /
COPY --from=builder /workspace/token-lifetime-webhook /token-lifetime-webhook
USER 65532:65532
ENTRYPOINT ["/token-lifetime-webhook"]
