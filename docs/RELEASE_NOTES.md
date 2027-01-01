> **Experimental. No warranty. Use it at your own risk.** This is not an emergency phone: numbers such as 190, 192 and 193 are refused. Calls go through your line and may be charged. Not affiliated with TP-Link, Intelbras or any carrier.

### Which file is for your router

| Router | File | How to install |
|---|---|---|
| **TP-Link NX620v** | `nx620v-all-*.tar.gz` | The **Phone** tab of [NX620v Suite](https://github.com/londresarthur/nx620v-suite) installs it, in a panel version that supports this package. NX620v Suite 2.2.1 and older use 0.2.x, which stays available. |
| **Intelbras GX3000** with OpenWrt | `gx3000-vowifi-*.apk` | Copy it to the router and run `apk add --allow-untrusted --no-network FILE`. Then open **Services > Telefone SIP**. |

The GX3000 needs the [OpenWrt port](https://github.com/amorim/gx3000-openwrt) 0.4.0. The package does not work on the original Intelbras firmware. To update it, install the new file over the old one. The settings and the received SMS are kept.

| Router | VoLTE | VoWiFi |
|---|---|---|
| TP-Link NX620v | yes, the recommended path | yes, a backup |
| Intelbras GX3000 | no | yes; the RJ-11 port does not call while it is on |

> **GX3000: do not use 0.3.0, 0.3.1 or 0.3.2.** The line stops when a call with the AMR-NB voice codec is answered. Install this version over them.

### New since 0.3.3

- **New name:** the repository `nx620v-phone` is now `router-phone`. Old links lead here, and the package names stay the same.
- **Programs:** no change.

### New in 0.3.3

- **GX3000, answered calls:** the voice codecs had an instruction that the processor of this router does not know, which stopped the engine. They are now built for both routers, and each release runs the audio tests on an emulated Cortex-A53.
- **NX620v:** the same codecs, built for plain ARMv8.0. No other change.

### New in 0.3.2

- **GX3000, waiting for the SIM:** without a SIM card, the service asks the modem one light question at growing intervals, instead of reading the card every ten seconds. The page says when the card is missing, wants its PIN or the modem does not answer. Tested with a simulated modem.

### New in 0.3.1

- **One program:** `mdd-phone` has the four programs in one file. The GX3000 package takes 6.5 MB of the router instead of 13.7 MB, and updates no longer stop for lack of space.
- **One file for each router:** `nx620v-all` has the same single program for the NX620v, and replaces `nx620v-phone` and `nx620v-vowifi`. The panel must run `mdd-phone NAME ARGUMENTS`, such as `mdd-phone mdd-sip CONFIG.json`.

### New in 0.3.0

- **Intelbras GX3000:** package with its own page. The programs recognize the router.
- **Service numbers:** `mdd-sip` can be allowed to dial chosen customer service numbers of carriers (103xx, 105xx and 106xx). Off by default on the NX620v.
- **Refused calls** now leave the reason in the log, with long numbers masked.
- **VoWiFi engine built for ARMv8.0**, so that one program serves both routers.

### Tested so far

- **NX620v, this generation:** with 0.3.4 on 724-11, calls worked in both directions over VoLTE and over VoWiFi, with audio both ways, for 8 to 20 seconds each. The other results below for that router are from 0.2.2 and older.
- **Intelbras GX3000:** VoWiFi on 724-11. 0.3.3 was installed over 0.3.2, the line registered, and the 29 audio tests passed on the router; the previous codecs stopped at the first one. Two incoming calls rang and were answered with 0.3.2, and stopped the engine. An incoming call with 0.3.3 lasted 17 seconds with the AMR-NB codec, without lost packets, and the line stayed registered. With 0.3.1 the line stayed registered for over 8 hours and an outgoing call worked. The return of the line after a restart was seen with an earlier package.
- **NX620v, VoLTE:** calls worked on networks 724-11, 724-77, 724-03 (with G.722 RTP), and 724-10 (5G SA with automatic EPS Fallback to LTE and Fast Return to 5G SA). On network 724-02, an outgoing call worked since 0.2.2; incoming calls were not tested there.
- **NX620v, VoWiFi:** calls and incoming SMS worked on 724-11. Network 724-77 refused the line.
- **Not proven:** sending SMS. The carrier accepted the messages and then reported them as not delivered.

### License and source

GNU AGPL 3.0, with parts under the GNU GPL 3.0. Each package carries the license texts and names the exact commit it was built from. The source is this repository, at this tag.

`SHA256SUMS.txt` has the checksums.
