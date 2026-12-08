# Workflows module image.
FROM golang:1.27 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -o /out/workflows ./cmd/workflows

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/workflows /workflows
EXPOSE 8080
ENTRYPOINT ["/workflows", "serve"]
