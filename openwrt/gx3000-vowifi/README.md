# OpenWrt package for the Intelbras GX3000

Installs `mdd-sip`, `mdd-vowifi` and `mdd-aka-at` as one service, with a page in LuCI (**Services > Telefone SIP**, in Portuguese). Made for the [GX3000 port of OpenWrt](https://github.com/amorim/gx3000-openwrt), version 0.4.0.

Only VoWiFi works on this router. Its modem sends the voice of VoLTE calls directly to the RJ-11 port, so `mdd-volte` has no sound to read.

## Build

Build the programs as the [release workflow](../../.github/workflows/release.yml) does, then:

```sh
openwrt/gx3000-vowifi/build.sh 0.3.0 BIN_DIR /path/to/apk OUTPUT_DIR
```

`apk` comes from apk-tools 3, the package manager of OpenWrt. The package is not signed.

## Install

```sh
apk add --allow-untrusted --no-network /tmp/gx3000-vowifi.apk
```

The line comes turned off, with a random password. Turn it on in the page. While it is on, the modem's own calls and the RJ-11 port are off, because a carrier splits the calls between two registrations. Turning it off, or removing the package, gives them back.

| Path | Content |
|---|---|
| `/etc/config/vowifi` | settings of the page |
| `/etc/vowifi/sms.jsonl` | SMS received over VoWiFi |
| `/var/run/vowifi` | files written at each start, with the identity of the line |

**Emergency numbers are refused, and the RJ-11 port does not call while the line is on.** Keep another phone.
