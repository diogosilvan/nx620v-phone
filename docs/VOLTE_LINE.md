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
| Registering for VoLTE | works on networks 724-11, 724-10 (including 5G SA), 724-03 and 724-02 |
| Audio in both directions at 16 kHz | works |
| Caller's number | reported by the modem |
| `mdd-volte` with `mdd-sip` and a SIP phone | outgoing and incoming calls worked in PCMU on 724-11; outgoing call worked with G.722 RTP on 724-03 and in PCMA on 724-02 |
| 5G SA operation | IMS registers over 5G SA; on cells without pure VoNR, the network performs EPS Fallback to LTE for the call and Fast Return back to 5G SA on hangup |
| Time to register | about 2 to 5 seconds (about 4 to 12 seconds on the first start when IMS NVRAM settings are updated) |
| Cost on the router | about 1.5% of one core and 16 MB of memory for `mdd-volte`, without a call |
| Keys (DTMF) | simulated only |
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
- Before registering, if the modem is not already registered on IMS, `mdd-volte` checks the MediaTek IMS NVRAM keys (`AT+ECFGGET`) and updates only those that block VoLTE registration on stock NX620v firmware:
  - `voice_support=1`, `sms_support=1`, `mncmcc_pass_flag=0`, `nw_vops_rule=0`.
  - `user_agent="TP-Link NX620v"` when the modem still has MediaTek's default `"VoLTE/WFC UA"` (or an empty value), which some carrier IMS cores reject with SIP 404. Any other custom `user_agent` is preserved.
  - `UA_net_ipsec` is set for known carrier profiles (`0` for TIM Brasil `724-02`/`724-03`/`724-04`, `1` for Vivo/Claro `724-05`/`724-06`/`724-10`/`724-11`/`724-23`) because the modem does not always reload SBP settings on SIM swaps. Where `1` is expected, any value other than `0` is kept: one router registered on 724-11 with `3`. The network is the SIM's own, even when it uses another one's radio. For unknown networks, the modem's current value is kept, and the other one (`1` <-> `0`) is tried halfway through the registration timeout if registration is still pending.
  - If no key needs changing, nothing is written to NVRAM and the radio is not cycled. When at least one key changes, the modem briefly cycles the radio (`AT+CFUN=4`/`1`) so the IMS controller reloads NVRAM and clears any cached `Retry-After` backoff. The router has no internet for some seconds during that cycle.
  - A line that fails is started again and again, so these cycles are limited: the other `UA_net_ipsec` value is tried once per SIM, only with coverage and only if the line never registered with the current one. If it does not help, the previous value is put back, with one more radio cycle. A setting the modem accepts but does not keep is not written again. This memory is lost when `mdd-volte` restarts or the SIM changes.
  - NVRAM keys written here stay saved when the line stops so subsequent starts avoid extra NVRAM writes and radio interruptions.
- Starting the line turns the modem's IMS switch and its voice path on. Stopping restores both.
  If the process is killed or the router loses power, the IMS switch may stay on.
- Never run this line and the VoWiFi line together: the carrier would split calls between them.
- One call at a time. Without a registered phone, an incoming call just rings.
- The firmware may ring its analog phone port at the same time.
- Numbers with fewer than 8 digits are refused here, and `mdd-sip` refuses emergency numbers:
  **never rely on it for emergency calls.**
- No audio, SIM identity or phone number is written to the log.
