#!/usr/bin/env bash
# Собирает бота и ставит/обновляет его на сервере одной командой (запуск на Mac из папки проекта).
#
#   bash deploy/deploy.sh ПОЛЬЗОВАТЕЛЬ@АДРЕС           — обновить бота (настройки и состояние на сервере не трогаются)
#   bash deploy/deploy.sh ПОЛЬЗОВАТЕЛЬ@АДРЕС --first   — первая установка: заодно отвезти .env и state.json
#
# Адрес можно один раз вписать в .env строкой DEPLOY_HOST=пользователь@адрес — тогда хватит `bash deploy/deploy.sh`.
set -euo pipefail
cd "$(dirname "$0")/.."

HOST=""
FIRST=""
for a in "$@"; do
  case "$a" in
    --first) FIRST=1 ;;
    *) HOST="$a" ;;
  esac
done
if [ -z "$HOST" ] && [ -f .env ]; then
  HOST="$(sed -n 's/^DEPLOY_HOST=//p' .env | tail -n 1 | tr -d "\"' ")"
fi
[ -n "$HOST" ] || { echo "Укажи сервер: bash deploy/deploy.sh пользователь@адрес (или впиши DEPLOY_HOST= в .env)"; exit 1; }

echo "1/3 сборка…"
bash deploy/build.sh >/dev/null

echo "2/3 копирую на ${HOST}..."
files=(dist)
if [ -n "$FIRST" ]; then
  echo "    первая установка: беру ещё .env и state.json (бот на Mac должен быть остановлен!)"
  for f in .env state.json; do
    [ -f "$f" ] && files+=("$f")
  done
fi
ssh "$HOST" 'mkdir -p ~/dedline-bot'
scp -q -r "${files[@]}" "$HOST:dedline-bot/"

echo "3/3 установка (sudo на сервере спросит пароль)…"
ssh -t "$HOST" 'cd ~/dedline-bot/dist && sudo bash install.sh'

if [ -n "$FIRST" ]; then
  echo
  echo "Копии .env и state.json остались на сервере в ~/dedline-bot/ (бот работает с /opt/dedline-bot)."
  echo "В них токен и cookie — когда убедишься, что бот запустился, их можно удалить:"
  echo "  ssh $HOST 'rm ~/dedline-bot/.env ~/dedline-bot/state.json'"
fi
