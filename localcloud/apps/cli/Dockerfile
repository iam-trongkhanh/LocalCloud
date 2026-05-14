FROM golang:1.23-bookworm

WORKDIR /src/apps/cli
COPY apps/cli/go.mod apps/cli/go.sum ./
RUN go mod download
COPY apps/cli ./

ENTRYPOINT ["go", "run", "./cmd/localcloud"]
