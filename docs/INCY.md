# Совместимость с INCY

Реализация сверена с официальной документацией:
https://docs.incy.cc/subscription-format/ , https://docs.incy.cc/hwid/ ,
https://docs.incy.cc/en/premium-api/ .

## HTTP-профиль запроса (`internal/sub/fetch.go`)

Заголовки ровно как в документации (раздел «Заголовки запроса»):

| Заголовок | Значение |
|---|---|
| `User-Agent` | `INCY/4.0.3/Android` |
| `Accept` | `*/*` |
| `Accept-Language` | `ru-RU` (из `device.locale`) |
| `Accept-Encoding` | `gzip` |
| `x-app-version` | `4.0.3` |
| `x-device-locale` | `ru` |
| `x-client` | `INCY` |
| `x-hwid` / `X-Device-ID` | собственный HWID шлюза |
| `x-device-os` | `Android` |
| `x-ver-os` | версия Android (`getprop ro.build.version.release`) |
| `x-device-model` | модель (`getprop ro.product.model`) |

## Обработка ответа

- метаданные из заголовков имеют приоритет над inline: `profile-title`,
  `announce`, `profile-update-interval`, `subscription-userinfo`
  (`expire > 32000000000` трактуется как миллисекунды);
- `new-domain` меняет host, `new-url` — весь адрес; новый URL сохраняется и
  используется для последующих обновлений;
- `404`/`410` — подписка удалена провайдером: без перебора хостов, как в
  документации; `429`/5xx — ретраи с backoff;
- при ошибке обновления продолжает действовать последняя рабочая версия
  (`data/subscription.json` + raw-тело `data/subscription.raw`).

## Форматы тела (`internal/sub/parse.go`, `internal/sub/jsoncfg.go`)

1. Base64 (std и URL-safe) → список ссылок.
2. Plain-текст: по одной ссылке на строку (`vless://`, `vmess://`, `trojan://`,
   `ss://`, `socks://`, ...).
3. JSON: массив полных xray-конфигов или одиночный конфиг (outbounds → ноды).
4. Смешанный: ссылки + спецстроки `#profile-title:` (в т.ч. `base64:`),
   `#announce:`, `#profile-update-interval:`, `://autorouting/...`,
   `://routing/...`; также мета-строки вокруг base64-блока.
5. WireGuard/AmneziaWG `.conf` / `awg://` — распознаются, помечаются как
   неподдерживаемые с предупреждением.

`ssr://`, `tuic://`, `hysteria*://` пропускаются с warning (как в INCY).

## HWID (`internal/hwid`)

Реализован задокументированный алгоритм:

```
deviceId = SHA256("androidId|manufacturer|model|brand|device|product|board|hardware")
hwid     = hashToUuid(SHA256("incy_hwid_" + deviceId))   // 8-4-4-4-12, верхний регистр
```

Шлюз **не копирует** HWID чужого устройства: при первом запуске генерируется
собственный случайный `deviceId` (хранится в `config.json`, 0600), из него
вычисляется HWID. Тем самым провайдер видит отдельное зарегистрированное
устройство, лимит устройств соблюдается, обход ограничений не выполняется.
Если провайдер требует привязку через Premium API (`alwaysHwidEnable`),
заголовки `x-hwid`/`X-Device-ID` отправляются всегда (флаг `device.sendHwid`).

### Ручной HWID (`hwidOverride`)

HWID можно задать вручную — он имеет приоритет над автогенерированным и
используется в заголовках `x-hwid`/`X-Device-ID` при каждом запросе:

```bash
vgw config set-hwid 39DA3CB6-89A5-300C-1494-EDBB0F5F27F6 \
                     'samsung SM-A245F' 16  # UUID + модель/OS для согласованного профиля
vgw config clear-hwid                                      # вернуть автогенерированный
vgw doctor        # покажет источник: manual / auto
vgw config show   # поле device.hwidOverride
```

Значение хранится в `config.json` (0600) как `device.hwidOverride` и никогда
не попадает в логи (см. `internal/logx`).

Если провайдер отклоняет профиль, он может отдать заглушки `0.0.0.0:1` —
vgw отфильтровывает их и пишет warning; при сплошных заглушках обновление
считается неудачным и остаётся последняя рабочая версия подписки.
Заголовки `x-device-os`/`x-ver-os`/`x-device-model` отправляются всегда;
модель/OS можно задать через `set-hwid <UUID> <model> <osVer>` или
`vgw config set model|osVersion|locale|clientVersion <value>`.

## Premium API

Изучен (см. `docs.incy.cc/en/premium-api/`): endpoint
`GET /api/subscription/config?h=<domainHash>&hwid=<sha256(hwid)>`,
`settings.fallbackHosts` в JSON-ответах. Для работы шлюза достаточно
документированного HTTP-интерфейса подписки — отдельнаяPremium-инфраструктура
INCY не реализуется намеренно.
