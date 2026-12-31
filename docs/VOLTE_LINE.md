# VoLTE line (`mdd-volte`)

**Experimental.** `mdd-volte` lets `mdd-sip` use the calls of the router's own modem. It replaces
`mdd-vowifi` and `mdd-aka-at` and speaks the same local protocol, so the extension needs no change.

```text
carrier <-- VoLTE --> modem <-- sound card --> mdd-volte <-- loopback --> mdd-sip <-- SIP --> phone
```

It is written for one device, the TP-Link NX620v (MediaTek MT6880), and depends on its firmware tools,
sound card layout and audio service. It must run as root on the router.

## Status

| What | State |
|---|---|
| Registering for VoLTE | works on the carrier 724-11 |
| Audio in both directions at 16 kHz | works |
| Caller's number | reported by the modem |
| `mdd-volte` with `mdd-sip` and an Android SIP phone | one outgoing (22 s) and one incoming call (28 s) worked, both in PCMU |
| Time to register | about 5 seconds |
| Cost on the router | about 1.5% of one core and 16 MB of memory for `mdd-volte`, without a call |
| G.722 on a real call, keys (DTMF) | simulated only |
| Staying connected for hours | not tested |
| Text messages | not handled; they stay in the modem |

## Configuration

```json
{"listen": "127.0.0.1:18080", "token": "at least 32 random characters"}
```

Use the same address and token as the engine of `mdd-sip`, and `"register": true` there to keep the line up.

## Behaviour

- The firmware keeps reporting the IMS switch as off after it is turned on, even with the modem registered.
  The program trusts the reply to the request and `AT+CIREG?` instead.
- Starting the line turns the modem's IMS switch and its voice path on. Stopping restores both.
  If the process is killed or the router loses power, the IMS switch may stay on.
- Never run this line and the VoWiFi line together: the carrier would split calls between them.
- One call at a time. Without a registered phone, an incoming call just rings.
- The firmware may ring its analog phone port at the same time.
- Numbers with fewer than 8 digits are refused here, and `mdd-sip` refuses emergency numbers:
  **never rely on it for emergency calls.**
- No audio and no phone number is written to the log.
