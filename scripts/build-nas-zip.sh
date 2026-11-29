#!/usr/bin/env bash
# Đóng gói TailDesk Web cho NAS: dist/TailDesk-NAS-Docker-<phiên bản>.zip
set -euo pipefail
cd "$(dirname "$0")/.."
VER="${TAILDESK_VERSION:-1.2.7}"
OUT="$PWD/dist"; mkdir -p "$OUT"
TMP="$(mktemp -d)"; D="$TMP/taildesk-web"
mkdir -p "$D/app/web" "$D/data"
( cd nas/server && CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags "-s -w" -o "$D/app/taildesk-nas" . )
chmod +x "$D/app/taildesk-nas"
cp nas/docker-compose.yml nas/HUONG-DAN.txt "$D/"
cp nas/env.example "$D/.env"
cp -r web/. "$D/app/web/"
rm -f "$D/app/web/admin.html"
echo "$VER" > "$D/app/VERSION"
echo "Thư mục lưu danh sách máy tính. Giữ nguyên khi cập nhật." > "$D/data/README.txt"
rm -f "$OUT/TailDesk-NAS-Docker-$VER.zip"
( cd "$TMP" && zip -qr -X "$OUT/TailDesk-NAS-Docker-$VER.zip" taildesk-web )
rm -rf "$TMP"
echo "Đã tạo $OUT/TailDesk-NAS-Docker-$VER.zip"
