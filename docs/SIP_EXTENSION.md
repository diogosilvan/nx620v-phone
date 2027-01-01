# SIP extension (`mdd-sip`)

`mdd-sip` lets a softphone, an IP phone or a PBX on the local network make and receive calls on the VoWiFi line. Phones register with it as they would with any SIP server.

**It has only been tested with a simulated phone and a simulated carrier.**

## Configuration

```json
{
  "listen": "192.168.0.1:5062",
  "user": "home",
  "password": "CHANGE-THIS-LONG-PASSWORD",
  "engine": "http://127.0.0.1:39001",
  "token": "THE-IPC-TOKEN-OF-THE-PROVIDER",
  "area_code": "11",
  "register": true,
  "max_call_minutes": 120
}
```

| Field | Meaning |
|---|---|
| `listen` | private IPv4 address and UDP port. Port 5062 avoids routers that rewrite SIP traffic on port 5060 |
| `user`, `password` | the phone's account; the password needs 12 characters or more |
| `engine`, `token` | `ipc.listen` and `ipc.token` of the provider |
| `area_code` | optional; completes numbers dialed without an area code |
| `register` | start the line at the carrier and try to keep it registered |
| `max_call_minutes` | longest call; 0 or missing means 120, the maximum is 600 |
| `international` | accept numbers of other countries, dialed with `+`; off by default. Since 0.2.2: older versions refuse a file with this field |
| `service_numbers` | optional list of carrier service numbers that may be dialed: five digits starting with 103, 105 or 106. Older versions refuse a file with this field |
| `service_context` | required with `service_numbers`: the domain where they are valid, e.g. `ims.mnc011.mcc724.3gppnetwork.org`. VoWiFi only |

Keep the file private, with mode `0600`. Then run:

```sh
mdd-sip /data/vowifi/sip.json
```

## Setting up a phone

| Setting | Value |
|---|---|
| Server | the address and port in `listen` |
| Transport | UDP |
| Media encryption | none |
| Codecs | G.722 first, then PCMA and PCMU |

On Android, let the app run in the background and exclude it from battery saving, or it will not ring. On iOS, apps cannot keep a SIP connection in the background: without a push service, which `mdd-sip` does not have, they ring only while open.

An Asterisk server should be able to register as a client with the same account. This has not been tried.

## Behaviour

- One call at a time. An incoming call rings up to four registered phones; the first to answer gets it.
- The phone chooses the codec. G.722 keeps 16 kHz audio when the carrier uses AMR-WB.
- Hold, resume and keypad digits work, over RTP (RFC 4733) or SIP INFO.
- The call ends if the phone sends no audio for 45 seconds, except on hold.
- If no phone is registered, the call keeps ringing at the carrier, which may send it to voicemail.

## Limits

- **Brazilian dialing rules.** Ordinary Brazilian landline and mobile numbers are accepted. Emergency, toll-free and premium numbers are refused. With `international` on, numbers of other countries are accepted too, but only when dialed with `+`; satellite, global, shared-cost and toll-free networks and `+1 900` stay refused. Premium numbers *inside* other countries are not recognized. This option was only simulated. To use another country's local format, change `allowed` and `dialed` in `internal/program/extension/server.go`.
- No SIP over TCP or TLS, no encrypted audio (SRTP), no video and no SMS over SIP.
- If the tunnel closes, the call in progress is lost. With `register` on, `mdd-sip` restarts the line when it is idle, at most once a minute after a successful start. This is simulated only; see the known problems in the [README](../README.md).

## Security

Calls cost money, and open SIP servers are attacked constantly. `mdd-sip` listens only on a private address, ignores requests from public ones, requires a password, and blocks an address for ten minutes after eight wrong ones. Signalling and audio are **not encrypted**: use it only on a trusted network or through a VPN, and never forward its port to the internet.
