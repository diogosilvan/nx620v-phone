# AT SIM bridge (`mdd-aka-at`)

The carrier authenticates the line by sending a challenge that only the SIM can answer. In the original project, MDD Core and MDD Agent take that challenge to the card. `mdd-aka-at` replaces both on a device whose SIM can only be reached through AT commands.

It opens a separate channel on the SIM (`AT+CCHO`), sends one authentication (`AT+CGLA`), returns the answer to the provider and closes the channel (`AT+CCHC`). The SIM's secret keys never leave the card.

## Requirements

- One of these, recognized automatically:
  - **TP-Link NX620v:** `/usr/sbin/mobile_cli`.
  - **Intelbras GX3000 with OpenWrt:** `uqmi` and the `at-daemon` service. Its modem refuses the three channel commands below, so they are sent as QMI requests.
- On any other device, a program that sends one AT command, given as its last argument, and prints the answer. The modem must support `AT+CRSM`, `AT+CCHO`, `AT+CGLA` and `AT+CCHC`.
- A line whose USIM application can authenticate for VoWiFi. ISIM is not supported.

## Configuration

`mdd-aka-at` reads the provider's own configuration file, which must have mode `0600`. This is a minimal file for a device without MDD Core. All values are examples:

```json
{
  "line_id": "line1",
  "provider_id": "native",
  "device_id": "router",
  "ipc": {
    "listen": "127.0.0.1:39001",
    "token": "RANDOM-TOKEN-A-32-CHARACTERS-OR-MORE",
    "state_path": "/data/vowifi/operations.db"
  },
  "agent": {
    "broker_url": "http://127.0.0.1:39002/v1/agent/aka",
    "broker_token": "RANDOM-TOKEN-B-32-CHARACTERS-OR-MORE",
    "card_id": "ICCID-OF-THE-ACTIVE-PROFILE"
  },
  "core": {
    "registration_url": "http://127.0.0.1:39002/v1/media/providers",
    "registration_token": "RANDOM-TOKEN-C-32-CHARACTERS-OR-MORE"
  },
  "sim": { "imsi": "001010123456789", "mcc": "001", "mnc": "01", "imei": "IMEI-OF-THE-DEVICE" },
  "network": { "epdg_address": "epdg.epc.mnc001.mcc001.pub.3gppnetwork.org" },
  "ims": { "access_network_info": "IEEE-802.11", "aka_app_preference": "usim" }
}
```

The ePDG name always has a three-digit MNC, so network 724-11 uses `mnc011.mcc724`.

## Running

Start `mdd-aka-at` first:

```sh
mdd-aka-at -config /data/vowifi/config.json -sms /data/vowifi/sms.jsonl
mdd-vowifi -config /data/vowifi/config.json
```

| Option | Meaning |
|---|---|
| `-config` | the provider's configuration file |
| `-at` | `auto` (default) recognizes the router; otherwise, the AT program and its fixed arguments |
| `-sms` | file for received SMS; requires the `core` section, and the `core` section requires it |

The provider starts idle. The line registers only when a client asks for it, for example `mdd-sip` with `"register": true`.

## Received SMS

Each message is one JSON line with `id`, `at`, `from` and `text`. It is written to disk before the provider is told that it arrived. If writing fails, the provider keeps the message and tries again. Repeated messages are ignored, and the 500 to 1000 most recent ones are kept.

The carrier's delivery reports about sent messages go to `delivery.jsonl`, in the same folder. An accepted message can still come back as `failed`.

A long SMS is stored only when all its parts have arrived. If the provider stops before that, the parts already received are lost.

## Safety

- It listens on loopback only and requires a token.
- It accepts nothing but authentication requests, and runs the AT program without a shell.
- It answers only if the active profile has the configured ICCID.
- It handles one challenge at a time, at most six per minute, and never repeats one on its own.
- It never logs challenges, keys, message contents or the ICCID.
