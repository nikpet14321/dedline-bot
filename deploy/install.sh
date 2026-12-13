#!/usr/bin/env bash
# Ставит или обновляет бота на Linux-сервере с systemd.
# Запуск на сервере из папки, где лежат файлы: sudo bash install.sh
# Уже лежащие на сервере .env и state.json не перезаписываются.
set -euo pipefail
cd "$(dirname "$0")"

APP=dedline-bot
DIR=/opt/$APP

[ "$(id -u)" -eq 0 ] || { echo "Запусти через sudo: sudo bash install.sh"; exit 1; }
command -v systemctl >/dev/null || { echo "На этой системе нет systemd"; exit 1; }

case "$(uname -m)" in
  x86_64|amd64)        ARCH=amd64 ;;
  i386|i486|i586|i686) ARCH=386 ;;
  aarch64|arm64)       ARCH=arm64 ;;
  *) echo "Неизвестная архитектура: $(uname -m)"; exit 1 ;;
esac
BIN="$APP-linux-$ARCH"
[ -f "$BIN" ] || { echo "Нет файла $BIN рядом со скриптом"; exit 1; }

# .env и state.json можно положить рядом со скриптом или на уровень выше
find_file() { for p in "./$1" "../$1"; do [ -f "$p" ] && { echo "$p"; return; }; done; }

if ! id "$APP" >/dev/null 2>&1; then
  useradd --system --home-dir "$DIR" --shell "$(command -v nologin || echo /bin/false)" "$APP"
  echo "создан пользователь $APP"
fi
install -d -m 700 -o "$APP" -g "$APP" "$DIR"

systemctl stop "$APP" 2>/dev/null || true
install -m 755 "$BIN" "$DIR/$APP"
echo "программа установлена в $DIR/$APP ($ARCH)"

for f in .env state.json; do
  if [ -f "$DIR/$f" ]; then
    echo "$f уже есть на сервере — оставляю как есть"
  elif src="$(find_file "$f")" && [ -n "$src" ]; then
    install -m 600 -o "$APP" -g "$APP" "$src" "$DIR/$f"
    echo "$f скопирован"
  fi
done
[ -f "$DIR/.env" ] || { echo "Нет $DIR/.env — положи .env рядом со скриптом и запусти снова"; exit 1; }

install -m 644 "$APP.service" "/etc/systemd/system/$APP.service"
systemctl daemon-reload
systemctl enable --now "$APP"
sleep 2
systemctl --no-pager --lines=10 status "$APP" || true
echo
echo "Логи в реальном времени: journalctl -u $APP -f"
