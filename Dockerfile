FROM golang:1.25-alpine AS build
WORKDIR /src
RUN apk add --no-cache git ca-certificates
COPY go.mod go.sum* ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -ldflags="-s -w" -o /edge .

FROM alpine:3.20
RUN apk add --no-cache ca-certificates wget
COPY --from=build /edge /usr/local/bin/edge
EXPOSE 8080
USER nobody
ENTRYPOINT ["/usr/local/bin/edge"]
