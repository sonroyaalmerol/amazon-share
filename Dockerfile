FROM golang:1.27.5-trixie AS source
WORKDIR /src
COPY go.mod go.sum ./
COPY cmd/messenger/go.mod cmd/messenger/go.sum ./cmd/messenger/
RUN go mod download && cd cmd/messenger && go mod download
COPY cmd ./cmd
COPY internal ./internal

FROM source AS build
RUN go build -trimpath -o /out/amazon-share ./cmd/amazon-share && \
    cd cmd/messenger && CGO_ENABLED=1 go build -trimpath -o /out/messenger .

FROM debian:trixie-slim AS browser
ARG HEXIUM=151.0.7922.174.1
ADD --checksum=sha256:dcf51fa04cc1ee9b5339b680448c8ef96109247b023e905101c9f5c322b36a38 https://github.com/HeadlessXLabs/hexium-browser/releases/download/Hexium-${HEXIUM}/Hexium-${HEXIUM}-linux-x64.tar.gz /tmp/hexium.tar.gz
RUN mkdir /opt/hexium && tar --no-same-owner -xzf /tmp/hexium.tar.gz --strip-components=1 -C /opt/hexium

FROM debian:trixie-slim AS runtime
LABEL org.opencontainers.image.source="https://github.com/sonroyaalmerol/amazon-share"
RUN apt-get update && apt-get install -y --no-install-recommends \
    ca-certificates fonts-liberation fonts-noto-color-emoji libasound2t64 \
    libatk-bridge2.0-0t64 libcups2t64 libgbm1 libgtk-3-0t64 libnss3 \
    libxcomposite1 libxdamage1 libxfixes3 libxrandr2 libxkbcommon0 \
    && rm -rf /var/lib/apt/lists/*
COPY --from=browser /opt/hexium /opt/hexium
ENV HEXIUM_BINARY_PATH=/opt/hexium/chrome HOME=/tmp
WORKDIR /app
COPY examples ./examples
USER 1000:1000
RUN "$HEXIUM_BINARY_PATH" --version

FROM debian:trixie-slim AS novnc
WORKDIR /tmp
RUN apt-get update && apt-get download novnc && dpkg-deb -x novnc_*.deb /assets

FROM runtime AS login-runtime
USER root
RUN apt-get update && apt-get install -y --no-install-recommends \
    x11-utils x11vnc xauth xvfb \
    && rm -rf /var/lib/apt/lists/* \
    && install -d -m 1777 /tmp/.X11-unix
COPY --from=novnc /assets/usr/share/novnc /usr/share/novnc
COPY --from=novnc /assets/usr/share/doc/novnc /usr/share/doc/novnc
USER 1000:1000

FROM source AS login-build
RUN go build -trimpath -o /out/amazon-share-login ./cmd/login

FROM login-runtime AS login
COPY --from=login-build /out/amazon-share-login /usr/local/bin/
ENTRYPOINT ["amazon-share-login"]

FROM runtime
COPY --from=build /out/ /usr/local/bin/
ENTRYPOINT ["amazon-share"]
CMD ["serve"]
