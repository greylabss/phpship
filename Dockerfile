# phpship control plane: one Go binary plus the CLIs it shells out to.
FROM golang:1.27-bookworm AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -o /phpship ./cmd/phpship

FROM debian:bookworm-slim
RUN apt-get update && apt-get install -y --no-install-recommends \
		git docker-cli ca-certificates \
	&& rm -rf /var/lib/apt/lists/*
COPY --from=build /phpship /usr/local/bin/phpship
ENV PHPSHIP_ADDR=0.0.0.0:8080 PHPSHIP_ROUTER_ADDR=0.0.0.0:8081
ENTRYPOINT ["phpship", "server"]
