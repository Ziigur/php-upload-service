#!/bin/sh
# Build a Linux binary and install it on the server.
# Requires SSH_USER and SSH_HOST (set them in .env.local) and sudo rights there.
set -eu

# Load .env first (default values)
if [ -f .env ]; then
  export $(grep -v '^#' .env | xargs)
fi

# Load .env.local if it exists (overrides values)
if [ -f .env.local ]; then
  export $(grep -v '^#' .env.local | xargs)
fi

: "${SSH_USER:?Set SSH_USER in .env.local}"
: "${SSH_HOST:?Set SSH_HOST in .env.local}"
GOARCH="${GOARCH:-amd64}"

go test ./...
CGO_ENABLED=0 GOOS=linux GOARCH="$GOARCH" go build -trimpath -ldflags="-s -w" -o build/upload-service .

scp build/upload-service "$SSH_USER@$SSH_HOST:/tmp/upload-service"
ssh -t "$SSH_USER@$SSH_HOST" 'sudo install -m 755 -o root -g root /tmp/upload-service /usr/local/bin/upload-service \
  && rm /tmp/upload-service \
  && sudo systemctl restart upload-service \
  && systemctl --no-pager status upload-service | head -n 5'
