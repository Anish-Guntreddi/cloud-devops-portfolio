# Build the sample-app and ship it on distroless.
# VERSION is provided by DeployLite via --build-arg VERSION={commit}.
ARG VERSION=dev

FROM golang:1.23 AS build
WORKDIR /src
# Module files first for layer caching.
COPY go.mod ./
RUN go mod download || true
COPY . .
ARG VERSION
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath \
    -ldflags="-s -w" \
    -o /out/sample-app .

FROM gcr.io/distroless/static-debian12
ARG VERSION
ENV VERSION=${VERSION}
ENV PORT=8000
EXPOSE 8000
COPY --from=build /out/sample-app /sample-app
USER nonroot:nonroot
ENTRYPOINT ["/sample-app"]
