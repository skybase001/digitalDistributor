FROM golang:1.25-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY migrations ./migrations
COPY internal ./internal
ARG APP=server
RUN CGO_ENABLED=0 go build -trimpath -o /server ./cmd/$APP

FROM scratch
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
COPY --from=build /server /server
USER 65532:65532
ENV HOST=0.0.0.0
EXPOSE 3000
ENTRYPOINT ["/server"]
