FROM golang:1.26 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o /out/mcp-memory ./mcp-memory

FROM gcr.io/distroless/static-debian12
COPY --from=build /out/mcp-memory /mcp-memory
ENV MCP_MEMORY_HOME=/data
VOLUME /data
EXPOSE 8765
ENTRYPOINT ["/mcp-memory"]
CMD ["serve", "--addr", "0.0.0.0:8765"]
