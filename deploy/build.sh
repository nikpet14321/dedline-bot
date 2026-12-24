#!/usr/bin/env bash
# Собирает бота под Linux в папку dist/ вместе с файлами для установки.
# Запуск на Mac из папки проекта: bash deploy/build.sh
set -euo pipefail
cd "$(dirname "$0")/.."

mkdir -p dist
built="$(TZ=Europe/Moscow date "+%d.%m.%Y в %H:%M")" # видно в приложении рядом с версией
for arch in amd64 386 arm64; do
  echo "сборка linux/${arch}..."
  CGO_ENABLED=0 GOOS=linux GOARCH="$arch" \
    go build -trimpath -ldflags "-s -w -X 'dedline-bot/internal/bot.built=${built}'" -o "dist/dedline-bot-linux-$arch" .
done
cp deploy/install.sh deploy/dedline-bot.service dist/

echo
echo "Готово: папка dist/"
echo "Скопируй на сервер вместе с .env и state.json, например:"
echo "  scp -r dist .env state.json ПОЛЬЗОВАТЕЛЬ@АДРЕС:~/dedline-bot/"
