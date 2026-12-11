FROM golang:1.27 AS build
WORKDIR /src
COPY . .
RUN CGO_ENABLED=0 go build -o /out/worker ./cmd/worker

FROM scratch
COPY --from=build /out/worker /worker
ENTRYPOINT ["/worker"]
