# Image du serveur : compilation Go, compilation de Stockfish, puis image d'exécution minimale.
# Construction : docker build -t tp2echecs/serveur:1.0.0 .

# --- 1. Serveur Go (binaire statique) ---
FROM golang:1.27.0-alpine3.23 AS go
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/ cmd/
COPY internal/ internal/
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/serveur ./cmd/serveur

# --- 2. Stockfish 19, compilé depuis les sources (binaire statique, réseau NNUE intégré) ---
FROM alpine:3.23 AS stockfish
RUN apk add --no-cache build-base git curl
RUN git clone --depth 1 --branch sf_19 https://github.com/official-stockfish/Stockfish.git /sf
WORKDIR /sf/src
# sse41-popcnt : fonctionne sur tout processeur x86-64 récent (avx2 n'est pas garanti).
RUN make -j"$(nproc)" build ARCH=x86-64-sse41-popcnt COMP=gcc EXTRALDFLAGS=-static \
 && strip stockfish && ./stockfish quit

# --- 3. Exécution : distroless « static », utilisateur nonroot (65532), sans shell ni gestionnaire de paquets ---
FROM gcr.io/distroless/static-debian12:nonroot@sha256:afa5c872c891853ca7fcf1f12c3edb23f7eeef36189728842dd51042ff57f7ab
COPY --from=go /out/serveur /usr/local/bin/serveur
COPY --from=stockfish /sf/src/stockfish /usr/local/bin/stockfish
ENV STOCKFISH_CHEMIN=/usr/local/bin/stockfish
USER 65532:65532
EXPOSE 8080/tcp 8081/udp 9000/udp
ENTRYPOINT ["/usr/local/bin/serveur"]
