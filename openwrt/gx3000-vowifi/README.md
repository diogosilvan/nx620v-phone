# OpenWrt package for the Intelbras GX3000

Installs `mdd-sip`, `mdd-vowifi` and `mdd-aka-at` as one service, with a page in LuCI (**Services > Telefone SIP**, in Portuguese). Made for the [GX3000 port of OpenWrt](https://github.com/amorim/gx3000-openwrt), version 0.4.0.

Only VoWiFi works on this router. Its modem sends the voice of VoLTE calls directly to the RJ-11 port, so `mdd-volte` has no sound to read.

## Build

The [release workflow](../../.github/workflows/release.yml) builds it. On a tag, the package goes to the release; on a work branch, it is in the `packages` artifact of the run. `build.sh` does the last step and can also run alone. The package is not signed.

## Install

```sh
apk add --allow-untrusted --no-network /tmp/gx3000-vowifi.apk
```

To update, run `apk del gx3000-vowifi` before `apk add`. Two versions do not fit in the memory of the router, and a direct update stops with "No space left on device", leaving the old version in place. The settings and the received SMS are kept.

The line comes turned off, with a random password. Turn it on in the page. While it is on, the modem's own calls and the RJ-11 port are off, because a carrier splits the calls between two registrations. Turning it off, or removing the package, gives them back.

| Path | Content |
|---|---|
| `/etc/config/vowifi` | settings of the page |
| `/etc/vowifi/sms.jsonl` | SMS received over VoWiFi |
| `/var/run/vowifi` | files written at each start, with the identity of the line |

**Emergency numbers are refused, and the RJ-11 port does not call while the line is on.** Keep another phone.
