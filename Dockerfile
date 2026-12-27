# syntax = docker/dockerfile:1

FROM node:24-slim AS frontend
WORKDIR /src/frontend
COPY frontend/package.json frontend/package-lock.json ./
RUN npm ci
COPY frontend ./
# The frontend's types are made from the API contract.
COPY docs/api ../docs/api
RUN npm run build

FROM golang:1.27 AS server
WORKDIR /src
COPY server/go.mod server/go.sum ./
RUN go mod download
COPY server ./
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /visst ./cmd/visst-api

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=server /visst /visst
COPY --from=frontend /src/frontend/dist /frontend
ENV FRONTEND_DIR=/frontend ADDR=:3000
EXPOSE 3000
ENTRYPOINT ["/visst"]
