# syntax=docker/dockerfile:1

# AGENT selects which command under ./cmd to build (e.g. pr-approver, jira-bot).
ARG AGENT=pr-approver

FROM golang:1.24 AS build
ARG AGENT
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/agent ./cmd/${AGENT}

FROM gcr.io/distroless/static-debian12:nonroot
WORKDIR /app
COPY --from=build /out/agent /app/agent
USER nonroot:nonroot
ENTRYPOINT ["/app/agent"]
