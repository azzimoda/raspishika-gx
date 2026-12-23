FROM golang:1.27-alpine

RUN apk add --no-cache chromium gcc musl-dev

WORKDIR /app

COPY go.mod go.sum ./
RUN go mod download

COPY . .

RUN --mount=type=cache,target=/root/.cache/go-build CGO_ENABLED=1 go build -v -o bot ./cmd/bot
RUN --mount=type=cache,target=/root/.cache/go-build CGO_ENABLED=1 go build -v -o adminbot ./cmd/adminbot
RUN --mount=type=cache,target=/root/.cache/go-build CGO_ENABLED=1 go build -v -o vkbot ./cmd/vkbot
RUN --mount=type=cache,target=/root/.cache/go-build CGO_ENABLED=1 go build -v -o fakevkbot ./cmd/fakevkbot
RUN --mount=type=cache,target=/root/.cache/go-build CGO_ENABLED=1 go build -v -o dashboard ./cmd/dashboard
# One-shot migration runner, so bot/adminbot/vkbot never migrate the shared
# SQLite file concurrently.
RUN --mount=type=cache,target=/root/.cache/go-build CGO_ENABLED=1 go build -v -o migrate ./cmd/migrate
# One-shot SQLite -> PostgreSQL data copy for the prod cutover.
RUN --mount=type=cache,target=/root/.cache/go-build CGO_ENABLED=1 go build -v -o sqlite2pg ./cmd/sqlite2pg

ENTRYPOINT ["/app/bot"]
