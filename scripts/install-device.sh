#!/usr/bin/env bash
# Installs the gateway on a rooted X96 Mini over adb.
# Usage: scripts/install-device.sh [device-serial]
set -euo pipefail
cd "$(dirname "$0")/.."

SERIAL="${1:-}"
ADB="adb"
[ -n "$SERIAL" ] && ADB="adb -s $SERIAL"

DEST="/data/adb/vless-gateway"
DEVICE_HWID="39DA3CB6-89A5-300C-1494-EDBB0F5F27F6"
DEVICE_MODEL="samsung SM-A245F"
DEVICE_OSVER="16"

echo "== building =="
bash scripts/build.sh >/dev/null

echo "== pushing binaries =="
$ADB shell "su -c 'mkdir -p $DEST/bin $DEST/logs'"
$ADB push build/vgw-android-arm64 /data/local/tmp/vgw
$ADB shell "su -c 'cp /data/local/tmp/vgw $DEST/bin/vgw && chmod 755 $DEST/bin/vgw && rm /data/local/tmp/vgw'"

echo "== device checks =="
$ADB shell "su -c '$DEST/bin/vgw doctor' || true"

echo
echo "Готово. Далее на устройстве (adb shell / su):"
echo "  $DEST/bin/vgw config sub '<ссылка-подписки>'"
echo "  $DEST/bin/vgw config set-hwid '$DEVICE_HWID' '$DEVICE_MODEL' $DEVICE_OSVER"
echo "  $DEST/bin/vgw config set-vpn-user <логин> <пароль>"
echo "  $DEST/bin/vgw install            # скачает Xray-core под ABI устройства"
echo "  $DEST/bin/vgw vpn certgen        # CA + серверный сертификат для IKEv2"
echo "  $DEST/bin/vgw autostart install  # автозапуск после перезагрузки"
echo "  $DEST/bin/vgw gateway start"
