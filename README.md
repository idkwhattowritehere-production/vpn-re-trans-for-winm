# VLESS Gateway for Android TV (X96 Mini)

Консольный (TUI/CLI) VLESS-шлюз для rooted Android TV box **X96 Mini**.
Шлюз загружает VLESS-подписку (провайдер INCY-совместимый), группирует серверы
по регионам, позволяет выбрать сервер в терминале, подключается через VLESS
(Xray-core) и раздаёт интернет другим устройствам — в первую очередь
**Windows 10 Mobile** через встроенный IKEv2 VPN-клиент.

```
Windows 10 Mobile ──IKEv2──▶ X96 Mini (charon/libipsec TUN)
                                │  iptables REDIRECT/TPROXY
                                ▼
                             Xray-core ──VLESS/REALITY──▶ Internet
```

Никаких web-панелей: только терминал (Bubble Tea TUI + CLI).

## Состав

| Компонент | Технология | Назначение |
|---|---|---|
| `vgw` | Go (single binary, CGO=0) | супервизор, TUI/CLI, подписка, watchdog |
| Xray-core | официальный бинарник (`vgw install`) | VLESS/VMess/Trojan/SS, REALITY, TLS, WS, gRPC |
| strongSwan (charon + swanctl) | NDK-сборка (`scripts/build-strongswan-android.sh`) | IKEv2-сервер для Windows 10 Mobile |
| iptables | системный | REDIRECT/TPROXY, NAT, kill-switch |

## Быстрый старт (X96 Mini)

Установка одной строкой (с хоста с adb либо прямо на устройстве через root-консоль):

```bash
curl -fsSL https://raw.githubusercontent.com/idkwhattowritehere-production/vpn-re-trans-for-winm/main/install.sh | bash
```

**Важно:** pipe-вариант выполняется там, где запущен `bash`. На самой приставке
обычно нет `curl`/`wget`, поэтому команда запускается **с хоста** (pipe качает
скрипт и передаёт его локальному bash, который через adb зальёт бинарник на
приставку):

```bash
# на хосте (Arch: sudo pacman -S android-tools)
adb connect <IP-приставки>:5555          # если приставка по сети, а не по USB
curl -fsSL https://raw.githubusercontent.com/idkwhattowritehere-production/vpn-re-trans-for-winm/main/install.sh | bash -s -- <IP-приставки>:5555
```

Если запускать прямо на приставке — там должен быть curl, wget или busybox:

```bash
su -c 'wget -O /data/local/tmp/inst.sh https://raw.githubusercontent.com/idkwhattowritehere-production/vpn-re-trans-for-winm/main/install.sh; sh /data/local/tmp/inst.sh'
# либо: su -c 'busybox wget -O /data/local/tmp/inst.sh <тот же URL>; sh /data/local/tmp/inst.sh'
```

Ручной вариант без curl на приставке — скачать бинарник на хосте и залить по adb:

```bash
curl -fsSL https://raw.githubusercontent.com/idkwhattowritehere-production/vpn-re-trans-for-winm/main/bin/vgw-android-arm -o vgw   # 32-bit (armeabi-v7a)
adb push vgw /data/local/tmp/
adb shell "su -c 'mkdir -p /data/adb/vless-gateway/bin /data/adb/vless-gateway/logs /data/adb/vless-gateway/run /data/adb/vless-gateway/data /data/adb/vless-gateway/swanctl && cp /data/local/tmp/vgw /data/adb/vless-gateway/bin/vgw && chmod 755 /data/adb/vless-gateway/bin/vgw && rm /data/local/tmp/vgw && /data/adb/vless-gateway/bin/vgw config set-hwid 39DA3CB6-89A5-300C-1494-EDBB0F5F27F6 "samsung SM-A245F" 16'"
```

Скрипт сам скачает prebuilt-бинарник из `bin/`, положит его в `/data/adb/vless-gateway`, задаст HWID и запустит `vgw doctor`.

Либо из клона репозитория:

```bash
# 1. Сборка и установка с хоста (adb, root)
scripts/install-device.sh

# 2. На устройстве (adb shell, su):
vgw install                                  # xray под ABI устройства
vgw config sub 'https://s.elix.lol/sub/...'  # ссылка подписки
vgw config set-hwid 39DA3CB6-89A5-300C-1494-EDBB0F5F27F6  # ручной HWID (см. docs/INCY.md)
vgw config set-vpn-user phone MyPassword123  # пользователь IKEv2
vgw vpn certgen                              # CA + серверный сертификат
vgw autostart install                        # автозапуск (Magisk/KernelSU service.d)
vgw gateway start
vgw                                          # TUI
```

TUI: `↑↓` — навигация, `ENTER` — подключить сервер, `r` — обновить подписку,
`p` — ping всех серверов, `/` — поиск по региону, `g` — запустить шлюз,
`q` — выход.

## CLI

```
vgw                        TUI
vgw gateway start|stop|restart|status
vgw servers [--by-latency]
vgw select <id|name>
vgw subscription update|info
vgw ping
vgw logs [gateway|xray|charon] [-f]
vgw vpn status|clients|on|off|certgen
vgw config [show|sub <url>|set <k> <v>|set-vpn-user <name> <pass>]
vgw install [--bin xray|strongswan|none]
vgw doctor                 # проверка устройства (ABI, root, iptables, TUN, RAM)
vgw autostart install|remove|status
```

Все команды реально выполняют действия; управление идёт через control-socket
работающего демона (`gateway start/stop/restart/select/...`), без него —
локально.

## Как это работает

1. **Subscription Manager** (`internal/sub`) — загружает подписку с
   INCY-совместимым HTTP-профилем (см. [docs/INCY.md](docs/INCY.md)), парсит
   base64/plain/JSON/mixed форматы, сохраняет последнюю рабочую копию,
   поддерживает `new-domain`/`new-url`, `subscription-userinfo`,
   `profile-update-interval`, автообновление по таймеру.
2. **Xray-core** (`internal/xray`) — генерирует конфиг выбранной ноды
   (VLESS/VMess/Trojan/SS; REALITY, TLS, WS, gRPC, flow), валидирует его
   (`xray -test`), запускает процесс, при ошибке откатывается на предыдущий
   конфиг. Статистика — через gRPC API (`xray api statsquery`).
3. **VPN Gateway** (`internal/vpn`, `internal/router`) — strongSwan charon с
   kernel-libipsec создаёт TUN для IKEv2-клиентов; iptables направляет их
   трафик в Xray: DNS → локальный dokodemo (порт 53), TCP → REDIRECT, UDP →
   TPROXY (если поддерживается ядром). Kill-switch: всё, что не прошло через
   Xray, отбрасывается — утечек нет. Подробности: [docs/VPN-GATEWAY.md](docs/VPN-GATEWAY.md).
4. **Watchdog** (`internal/engine`) — проверяет выход в интернет через
   прокси-инбаунд, перезапускает Xray, при недоступности сервера переключается
   на лучший по пингу (настраивается), восстанавливает подписку после старта
   без сети.
5. **Автозапуск** (`internal/autostart`) — Magisk/KernelSU `service.d`, иначе
   ROM init.d. Восстанавливает последний выбранный регион из `state.json`.

## Windows 10 Mobile

Пошаговая инструкция: [docs/WINDOWS10MOBILE.md](docs/WINDOWS10MOBILE.md).
Кратко: встроенный VPN-клиент W10M (IKEv2 + EAP-MSCHAPv2), на телефон
устанавливается CA-сертификат шлюза (`vgw vpn certgen` → `pki/ca.crt`).

## Безопасность

- Секреты (ссылка подписки, пароли VPN) — только в `config.json` с правами 0600.
- Логи проходят цензуру: URL/UUID/токены не попадают в лог (`internal/logx`).
- HWID генерируется собственным идентификатором шлюза по задокументированному
  алгоритму INCY (без копирования чужих устройств).
- Administrative интерфейсы слушают только 127.0.0.1; VPN-порты не открываются
  в интернет без явной настройки.
- Проверка конфига перед применением; при ошибке — откат к рабочей версии.

## Сборка

```bash
scripts/build.sh          # android/arm64 + android/arm + linux/arm64 + host
go test ./...             # юнит-тесты (парсер, HWID, логи, регионы, xray, control)
```

Ограничения устройства учтены: статический Go-бинарий (~8 МБ), без glibc
(работает на Bionic), минимальный polling (watchdog 20 c, автообновление
подписки по интервалу провайдера), корректное завершение по SIGTERM.

Для 32-битных прошивок (armeabi-v7a) сборка идёт как `GOOS=linux GOARCH=arm
GOARM=7` — чистый статический ELF без интерпретатора, запускается на Bionic
напрямую. На Android без `/etc/resolv.conf` и `/etc/ssl/certs` vgw использует
встроенный резолвер (1.1.1.1/8.8.8.8) и загружает сертификаты из
`/system/etc/security/cacerts` и apex-пути conscrypt (см. `internal/netfix`).

## Известные ограничения

- strongSwan не поставляется готовым для Android — собирается по рецепту
  `scripts/build-strongswan-android.sh` (или из Termux/chroot). Без `charon`
  шлюз работает как прокси-only: `vgw doctor` покажет статус.
- TPROXY для UDP зависит от ядра X96 Mini; если ядро его не поддерживает,
  UDP (кроме DNS через туннель) блокируется kill-switch'ом — утечек нет.
- AmneziaWG/WireGuard-ссылки подписки распознаются, но пропускаются с
  предупреждением (xray не поддерживает obfuscation AWG).
