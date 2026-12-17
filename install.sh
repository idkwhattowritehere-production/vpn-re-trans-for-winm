#!/usr/bin/env bash
# One-line installer for the VLESS Gateway (vgw).
#
#   curl -fsSL https://raw.githubusercontent.com/idkwhattowritehere-production/vpn-re-trans-for-winm/main/install.sh | bash
#
# Modes (auto-detected):
#   - on-device (rooted Android, run via adb shell / Termux with su):
#       downloads the prebuilt binary straight to /data/adb/vless-gateway
#   - host PC/Mac with adb:
#       downloads the android-arm64 binary and pushes it to the device
#
# Optional: pass a device serial for the adb mode:
#   curl -fsSL .../install.sh | bash -s -- <device-serial>
set -euo pipefail

REPO="idkwhattowritehere-production/vpn-re-trans-for-winm"
BASE="https://raw.githubusercontent.com/$REPO/main/bin"
DEST="/data/adb/vless-gateway"
DEVICE_HWID="39DA3CB6-89A5-300C-1494-EDBB0F5F27F6"
DEVICE_MODEL="samsung SM-A245F"
DEVICE_OSVER="16"

C_Y="\033[1;36m"; C_R="\033[0;31m"; C_G="\033[0;32m"; C_N="\033[0m"
msg()  { printf "${C_Y}[vgw]${C_N} %s\n" "$*"; }
ok()   { printf "${C_G}[vgw]${C_N} %s\n" "$*"; }
die()  { printf "${C_R}[vgw] ERROR:${C_N} %s\n" "$*" >&2; exit 1; }

fetch() {
	if command -v curl >/dev/null 2>&1; then
		curl -fsSL "$1" -o "$2"
	elif command -v wget >/dev/null 2>&1; then
		wget -qO "$2" "$1"
	elif command -v busybox >/dev/null 2>&1 && busybox wget --help >/dev/null 2>&1; then
		busybox wget -qO "$2" "$1"
	else
		die "на устройстве нет curl/wget/busybox wget. Запустите установку с хоста через adb:
     curl -fsSL https://raw.githubusercontent.com/$REPO/main/install.sh | bash
  либо скачайте бинарник вручную: bin/vgw-android-arm (32-bit) / bin/vgw-android-arm64"
	fi
}

verify_sha() {
	command -v sha256sum >/dev/null 2>&1 || { msg "sha256sum не найден — проверка контрольной суммы пропущена"; return 0; }
	if fetch "$BASE/$1.sha256" "$2.sha256" 2>/dev/null && grep -q "$(sha256sum "$2" | cut -d' ' -f1)" "$2.sha256"; then
		ok "sha256 проверен"
		return 0
	fi
	die "контрольная сумма не совпала для $1"
}

next_steps() {
	cat <<EOF

Готово. Дальше на устройстве (adb shell, su):

  $DEST/bin/vgw config sub '<ссылка-подписки>'
  $DEST/bin/vgw config set-vpn-user <логин> <пароль>   # пользователь IKEv2 для Windows 10 Mobile
  $DEST/bin/vgw install            # скачает Xray-core под ABI устройства
  $DEST/bin/vgw vpn certgen        # CA + серверный сертификат для IKEv2
  $DEST/bin/vgw autostart install  # автозапуск после перезагрузки
  $DEST/bin/vgw gateway start
  $DEST/bin/vgw                    # TUI

HWID задан вручную: $DEVICE_HWID
Проверка:           $DEST/bin/vgw doctor
EOF
}

# ---------- mode detection ----------

SERIAL="${1:-}"
if [ -n "$SERIAL" ] && command -v adb >/dev/null 2>&1; then
	ADB="adb -s $SERIAL"
else
	ADB="adb"
fi

ON_DEVICE=0
if command -v getprop >/dev/null 2>&1 && [ "$(id -u)" = "0" ]; then
	ON_DEVICE=1
fi

# ---------- on-device install ----------

if [ "$ON_DEVICE" = "1" ]; then
	ABI="$(getprop ro.product.cpu.abi)"
	case "$ABI" in
		arm64-v8a)  ASSET="vgw-android-arm64" ;;
		armeabi*)   ASSET="vgw-android-arm" ;;
		x86_64)     ASSET="vgw-linux-amd64" ;;
		*)          die "неподдерживаемый ABI: $ABI" ;;
	esac
	msg "режим: на устройстве (ABI $ABI)"

	mkdir -p "$DEST/bin" "$DEST/logs" "$DEST/run" "$DEST/data"
	TMP="$DEST/bin/.vgw.tmp"
	fetch "$BASE/$ASSET" "$TMP"
	[ -s "$TMP" ] || die "не удалось скачать $BASE/$ASSET"
	verify_sha "$ASSET" "$TMP"
	chmod 755 "$TMP" && mv "$TMP" "$DEST/bin/vgw"
	ok "vgw установлен: $DEST/bin/vgw"

	if "$DEST/bin/vgw" config set-hwid "$DEVICE_HWID" "$DEVICE_MODEL" "$DEVICE_OSVER" >/dev/null 2>&1; then
		ok "HWID задан: $DEVICE_HWID ($DEVICE_MODEL, Android $DEVICE_OSVER)"
	fi
	"$DEST/bin/vgw" doctor || true
	next_steps
	exit 0
fi

# ---------- host + adb install ----------

command -v adb >/dev/null 2>&1 || die "adb не найден; установите его (arch: sudo pacman -S android-tools) или запустите скрипт прямо на устройстве (root)"
if ! "$ADB" get-state >/dev/null 2>&1; then
	die "устройство adb не найдено. Для приставки по сети сначала:
     adb connect <IP-приставки>:5555
  затем запустите этот скрипт снова (можно с серийником: | bash -s -- <IP>:5555).
  Подключённые устройства: adb devices"
fi

msg "режим: хост + adb"
TMP="$(mktemp)"
trap 'rm -f "$TMP"' EXIT
fetch "$BASE/vgw-android-arm64" "$TMP"
[ -s "$TMP" ] || die "не удалось скачать $BASE/vgw-android-arm64"
verify_sha "vgw-android-arm64" "$TMP"

"$ADB" shell "su -c 'mkdir -p $DEST/bin $DEST/logs $DEST/run $DEST/data'"
"$ADB" push "$TMP" /data/local/tmp/vgw
"$ADB" shell "su -c 'cp /data/local/tmp/vgw $DEST/bin/vgw && chmod 755 $DEST/bin/vgw && rm /data/local/tmp/vgw'"
ok "vgw установлен на устройство: $DEST/bin/vgw"

"$ADB" shell "su -c '$DEST/bin/vgw config set-hwid $DEVICE_HWID \"$DEVICE_MODEL\" $DEVICE_OSVER'" >/dev/null 2>&1 && \
	ok "HWID задан: $DEVICE_HWID ($DEVICE_MODEL, Android $DEVICE_OSVER)"

msg "проверки устройства:"
"$ADB" shell "su -c '$DEST/bin/vgw doctor'" || true
next_steps
