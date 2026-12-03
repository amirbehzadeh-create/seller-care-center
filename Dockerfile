# --- build ---
FROM golang:1.24-alpine AS build
WORKDIR /src
COPY . .
# go.sum is generated on the first build if missing; commit it afterwards (make tidy) for reproducible builds.
RUN go mod tidy && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/htcrm ./cmd/htcrm

# --- run ---
FROM alpine:3.20
RUN adduser -D -u 10001 htcrm
COPY --from=build /out/htcrm /app/htcrm
USER htcrm
EXPOSE 8080
ENTRYPOINT ["/app/htcrm"]
CMD ["serve"]
