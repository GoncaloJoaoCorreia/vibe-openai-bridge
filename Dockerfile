FROM golang:1.23 AS build
WORKDIR /src
COPY go.mod ./
COPY cmd ./cmd
COPY internal ./internal
RUN CGO_ENABLED=0 go build -o /out/bridge ./cmd/bridge

FROM python:3.12-slim
RUN pip install --no-cache-dir --root-user-action=ignore "mistral-vibe==3.2.7" "mcp==2.3.0"
RUN useradd --create-home --uid 1000 bridge && mkdir -p /workspace /home/bridge/.vibe && chown bridge:bridge /workspace /home/bridge/.vibe
COPY --from=build /out/bridge /usr/local/bin/bridge
USER bridge
ENV BRIDGE_BIND_ADDR=0.0.0.0 \
    BRIDGE_PORT=8080 \
    BRIDGE_SESSION_CWD=/workspace
EXPOSE 8080
HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 CMD python -c 'import os, urllib.request; req = urllib.request.Request("http://127.0.0.1:" + os.environ.get("BRIDGE_PORT", "8080") + "/healthz", headers={"Authorization": "Bearer " + os.environ.get("BRIDGE_AUTH_TOKEN", "")}); urllib.request.urlopen(req, timeout=4)'
CMD ["bridge"]
