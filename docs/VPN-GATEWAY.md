# VPN Gateway: strongSwan IKEv2 на rooted Android

## Почему strongSwan

Встроенный VPN-клиент Windows 10 Mobile поддерживает IKEv2 (и L2TP/IPsec).
Оба варианта требуют IPsec-стек на стороне шлюза; де-факто единственный
поддерживаемый и поддерживающий EAP-MSCHAPv2 сервер — **strongSwan**.
Проверка совместимости на Android:

- Android позволяет root-процессам создавать TUN-интерфейсы (`/dev/tun`);
- strongSwan собранный с `kernel-libipsec` дешифрует ESP в userspace и
  создаёт TUN — не зависит от XFRM-политик и SELinux-ограничений ядра;
- `charon` управляется через `vici`-сокет (`swanctl`), не требует init-скриптов.

## Архитектура

```
Windows 10 Mobile
  └─ IKEv2 (UDP 500/4500, NAT-T) ─▶ charon (kernel-libipsec)
                                      └─ tun_vgw: 10.8.0.1/24
iptables (internal/router):
  nat  PREROUTING -i tun_vgw -p udp --dport 53  → REDIRECT :53   (xray dns-in → 1.1.1.1 через туннель)
  nat  PREROUTING -i tun_vgw -p tcp --dport 53  → REDIRECT :53
  nat  PREROUTING -i tun_vgw -p tcp             → REDIRECT :15001 (xray tcp-in, followRedirect)
  mangle PREROUTING -i tun_vgw -p udp           → TPROXY :15002 (если ядро поддерживает)
  filter FORWARD -i tun_vgw                     → DROP           (kill-switch)
```

- **DNS-утечек нет**: весь DNS клиентов уходит в Xray (dns-in → outbound proxy).
- **Нет выхода мимо VLESS**: единственный путь из клиентской подсети —
  REDIRECT/TPROXY в Xray; остальное отбрасывается. Если Xray упал, пакеты
  просто не доставляются (не «уходят напрямую»).
- **UDP без TPROXY**: если ядро не поддерживает TPROXY (`vgw doctor`
  проверяет), UDP блокируется; TCP и DNS работают. Включить принудительно:
  `vgw config set tproxy on|off`.
- **MTU**: 1400 (`vpn.mtu`), учитывает оверхед IKEv2/ESP поверх VLESS.

## Файлы на устройстве

```
/data/adb/vless-gateway/
  bin/{vgw,xray,charon,swanctl}
  config.json          # 0600: ссылка подписки, VPN-пользователи, идентификатор
  swanctl/             # strongswan.conf, swanctl.conf, x509/, private/
  pki/                 # ca.crt (установить на телефон), server.crt/key
  data/                # subscription.json, subscription.raw, state.json
  logs/                # gateway.log, xray.log, charon.log
  run/                 # pid, control.sock, charon.vici
```

## Сборка strongSwan

Готовых официальных сборок strongSwan для Android нет. Варианты:

1. **NDK-сборка** (рекомендуется): `scripts/build-strongswan-android.sh`.
   Конфигурация: `charon`, `swanctl`, `vici`, `kernel-libipsec`,
   `eap-mschapv2`, `eap-identity`, `pem/pkcs1/x509`.
2. **Termux**: `pkg install root-repo && pkg install strongswan` — бинарники
   подхватываются из `/data/data/com.termux/files/usr/sbin/` автоматически.
3. **chroot/proot** с Debian: `/usr/sbin/charon`.

Проверка: `vgw doctor` → строка `charon (strongSwan)`.

## Несколько клиентов

charon обслуживает несколько SA одновременно; пул адресов `10.8.0.0/24`,
каждому клиенту свой адрес. `vgw vpn clients` показывает активные сессии
(`swanctl --list-sas`).

## Восстановление после перезагрузки

`vgw autostart install` пишет скрипт в `/data/adb/service.d/` (Magisk/KernelSU)
или `/system/etc/init.d/`. Скрипт ждёт 15 с (инициализация сети), затем
`vgw gateway start`: демон сам дожидается появления интернета, восстанавливает
подписку с диска, последний выбранный регион (`state.json`) и правила
маршрутизации.

## Известные компромиссы

- Windows 10 Mobile не поддерживает split-tunneling в ручном профиле — весь
  трафик телефона идёт в туннель (это соответствует критерию успеха).
- MOBIKE отключён (`mobike = no`): W10M-клиент стабильно работает с
  фиксированным NAT-T.
- ESP-in-UDP дешифруется в userspace (kernel-libipsec): на 4-ядерном S905W
  пропускная способность ограничена (~50–150 Мбит/с в зависимости от шифра).
