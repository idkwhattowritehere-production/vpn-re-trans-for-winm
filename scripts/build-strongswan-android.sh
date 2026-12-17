#!/usr/bin/env bash
# Cross-compiles strongSwan (charon + swanctl) for Android with the NDK.
#
# Produces the IKEv2 gateway binaries used by vgw:
#   build/strongswan/charon   (daemon, kernel-libipsec TUN + vici + eap-mschapv2)
#   build/strongswan/swanctl  (control client)
#
# Requirements: Android NDK r26+ ($ANDROID_NDK_HOME), autoconf, automake, libtool, pkg-config.
#
# Environment overrides:
#   STRONGSWAN_ARCH=arm64|armv7   target (default arm64)
#   ANDROID_API=28                API level (use 21 for very old boxes)
#   STRONGSWAN_DEV_TUN=/dev/tun   TUN device path (Android 9 uses /dev/tun,
#                                 newer Androids use /dev/net/tun)
#
# The binaries land in build/strongswan/; copy them to
# /data/adb/vless-gateway/bin/ (vgw finds them there automatically).
set -euo pipefail

: "${ANDROID_NDK_HOME:?Set ANDROID_NDK_HOME to your NDK path}"
API=${ANDROID_API:-28}
SWAN_VERSION=${STRONGSWAN_VERSION:-5.9.14}
DEV_TUN=${STRONGSWAN_DEV_TUN:-/dev/tun}
# Compiled into the binary: charon finds its config on the device without
# STRONGSWAN_CONF being exported (matches vgw's swanctl dir).
DEV_SYSCONF=${STRONGSWAN_DEV_SYSCONF:-/data/adb/vless-gateway/swanctl}

ROOT="$(pwd)/build/strongswan-src"
OUT="$(pwd)/build/strongswan"
mkdir -p "$ROOT" "$OUT"

case "${STRONGSWAN_ARCH:-arm64}" in
  arm64) HOST=aarch64-linux-android ;;
  armv7) HOST=armv7a-linux-androideabi ;;
  *) echo "unknown STRONGSWAN_ARCH: $STRONGSWAN_ARCH (use arm64|armv7)" >&2; exit 1 ;;
esac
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

# NDK r19+ unified headers: src/include/linux/udp.h redefines struct udphdr
# already declared by bionic netinet/udp.h -> guard it out.
UDP_H="src/include/linux/udp.h"
if [ -f "$UDP_H" ] && ! grep -q "_NETINET_UDP_H" "$UDP_H"; then
  sed -i '1i #ifndef _NETINET_UDP_H\n#define _NETINET_UDP_H' "$UDP_H"
  printf '#endif\n' >> "$UDP_H"
fi

LIBSSL="$($TOOLCHAIN/bin/${HOST}${API}-clang -print-file-name=libssl.so 2>/dev/null || true)"
OPENSSL_ARGS=()
if [ -n "$LIBSSL" ] && [ "$LIBSSL" != "libssl.so" ]; then
  OPENSSL_DIR="$(dirname "$(dirname "$LIBSSL")")"
  OPENSSL_ARGS=(--enable-openssl --with-openssl="$OPENSSL_DIR")
fi

# --enable-monolithic: with disabled defaults charon must be built self-contained,
# otherwise it looks for .so plugins at runtime and fails to start.
./configure \
  --host="$HOST" \
  --prefix="$OUT" \
  --sysconfdir="$OUT/etc" \
  --disable-defaults \
  --enable-monolithic \
  --enable-charon \
  --enable-swanctl \
  --enable-vici \
  --enable-kernel-libipsec \
  --with-dev-tun="$DEV_TUN" \
  --enable-kernel-netlink \
  --enable-socket-default \
  --enable-eap-mschapv2 \
  --enable-eap-identity \
  --enable-pem \
  --enable-pkcs1 \
  --enable-x509 \
  --enable-pubkey \
  --enable-revocation \
  --enable-updown \
  --enable-nonce \
  --enable-random \
  --enable-aes \
  --enable-hmac \
  --enable-sha1 \
  --enable-sha2 \
  --enable-md4 \
  --enable-md5 \
  --enable-des \
  --enable-gmp \
  "${OPENSSL_ARGS[@]}"

make -j"$(nproc)"

# Copy the built binaries directly (no `make install`: sysconfdir points at
# the DEVICE path so installing would try to create it on the build host).
cp src/charon/charon "$OUT/charon"
cp src/swanctl/swanctl "$OUT/swanctl"
$STRIP "$OUT/charon" "$OUT/swanctl" || true

echo
echo "== готово =="
ls -la "$OUT"/charon "$OUT"/swanctl
echo
echo "Установка на устройство:"
echo "  adb push $OUT/charon  /data/local/tmp/"
echo "  adb push $OUT/swanctl /data/local/tmp/"
echo "  adb shell su -c 'cp /data/local/tmp/charon /data/adb/vless-gateway/bin/ && cp /data/local/tmp/swanctl /data/adb/vless-gateway/bin/ && chmod 755 /data/adb/vless-gateway/bin/{charon,swanctl}'"
echo
echo "TUN path compiled in: $DEV_TUN (override: STRONGSWAN_DEV_TUN=/dev/net/tun)"
echo "sysconfdir compiled in: $DEV_SYSCONF (vgw пишет strongswan.conf туда)"
