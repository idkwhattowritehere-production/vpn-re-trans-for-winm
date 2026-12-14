#!/usr/bin/env bash
# Cross-compiles strongSwan (charon + swanctl) for Android with the NDK.
#
# Produces the IKEv2 gateway binaries used by vgw:
#   build/strongswan/charon   (daemon, kernel-libipsec TUN + vici + eap-mschapv2)
#   build/strongswan/swanctl  (control client)
#
# Requirements: Android NDK r26+ ($ANDROID_NDK_HOME), autoconf, automake, libtool, pkg-config.
#
# Run on the device side: copy binaries to /data/adb/vless-gateway/bin/
# (vgw finds them there automatically).
set -euo pipefail

: "${ANDROID_NDK_HOME:?Set ANDROID_NDK_HOME to your NDK path}"
API=${ANDROID_API:-28}
SWAN_VERSION=${STRONGSWAN_VERSION:-5.9.14}

ROOT="$(pwd)/build/strongswan-src"
OUT="$(pwd)/build/strongswan"
mkdir -p "$ROOT" "$OUT"

HOST=aarch64-linux-android
export TOOLCHAIN="$ANDROID_NDK_HOME/toolchains/llvm/prebuilt/linux-x86_64"
export CC="$TOOLCHAIN/bin/${HOST}${API}-clang"
export AR="$TOOLCHAIN/bin/llvm-ar"
export RANLIB="$TOOLCHAIN/bin/llvm-ranlib"
export STRIP="$TOOLCHAIN/bin/llvm-strip"
export PKG_CONFIG_PATH=""

cd "$ROOT"
if [ ! -f "strongswan-$SWAN_VERSION.tar.bz2" ]; then
  curl -LO "https://download.strongswan.org/strongswan-$SWAN_VERSION.tar.bz2"
fi
[ -d "strongswan-$SWAN_VERSION" ] || tar xf "strongswan-$SWAN_VERSION.tar.bz2"
cd "strongswan-$SWAN_VERSION"

./configure \
  --host="$HOST" \
  --prefix="$OUT" \
  --sysconfdir="$OUT/etc" \
  --disable-defaults \
  --enable-charon \
  --enable-swanctl \
  --enable-vici \
  --enable-kernel-libipsec \
  --enable-socket-default \
  --enable-kernel-netlink=no \
  --enable-eap-mschapv2 \
  --enable-eap-identity \
  --enable-pem \
  --enable-pkcs1 \
  --enable-x509 \
  --enable-openssl \
  --with-openssl="$(dirname "$(dirname "$("$TOOLCHAIN/bin/${HOST}${API}-clang" -print-file-name=libssl.so 2>/dev/null || true))")" 2>/dev/null || \
  ./configure \
  --host="$HOST" \
  --prefix="$OUT" \
  --sysconfdir="$OUT/etc" \
  --disable-defaults \
  --enable-charon \
  --enable-swanctl \
  --enable-vici \
  --enable-kernel-libipsec \
  --enable-socket-default \
  --enable-kernel-netlink=no \
  --enable-eap-mschapv2 \
  --enable-eap-identity \
  --enable-pem --enable-pkcs1 --enable-x509

make -j"$(nproc)"
make install

echo
echo "== готово =="
ls -la "$OUT/sbin" "$OUT/bin" 2>/dev/null || true
echo
echo "Установка на устройство:"
echo "  adb push $OUT/sbin/charon  /data/local/tmp/"
echo "  adb push $OUT/bin/swanctl  /data/local/tmp/"
echo "  adb shell su -c 'cp /data/local/tmp/charon /data/adb/vless-gateway/bin/ && cp /data/local/tmp/swanctl /data/adb/vless-gateway/bin/ && chmod 755 /data/adb/vless-gateway/bin/{charon,swanctl}'"
