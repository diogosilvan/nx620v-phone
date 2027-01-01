> **Experimental. No warranty. Use it at your own risk.** This is not an emergency phone: numbers such as 190, 192 and 193 are refused. Calls go through your line and may be charged. Not affiliated with TP-Link, Intelbras or any carrier.

### Which file is for your router

| Router | File | How to install |
|---|---|---|
| **TP-Link NX620v** | `nx620v-phone-*.tar.gz` and, optionally, `nx620v-vowifi-*.tar.gz` | The **Phone** tab of [NX620v Suite](https://github.com/londresarthur/nx620v-suite) downloads and checks them. Each panel accepts only the versions it knows. |
| **Intelbras GX3000** with OpenWrt | `gx3000-vowifi-*.apk` | Copy it to the router and run `apk add --allow-untrusted --no-network FILE`. Then open **Services > Telefone SIP**. |

The GX3000 needs the [OpenWrt port](https://github.com/amorim/gx3000-openwrt) 0.4.0. The package does not work on the original Intelbras firmware. To update it, install the new file over the old one. The settings and the received SMS are kept.

| Router | VoLTE | VoWiFi |
|---|---|---|
| TP-Link NX620v | yes, the recommended path | yes, a backup |
| Intelbras GX3000 | no | yes; the RJ-11 port does not call while it is on |

### New since 0.3.0

- **One program:** `mdd-phone` has the four programs in one file. The GX3000 package takes 6.5 MB of the router instead of 13.7 MB, and updates no longer stop for lack of space.
- **`nx620v-all`:** the same single program for the NX620v, for a panel that supports it. The current panels keep using `nx620v-phone` and `nx620v-vowifi`.

### New in 0.3.0

- **Intelbras GX3000:** package with its own page. The programs recognize the router.
- **Service numbers:** `mdd-sip` can be allowed to dial chosen customer service numbers of carriers (103xx, 105xx and 106xx). Off by default on the NX620v.
- **Refused calls** now leave the reason in the log, with long numbers masked.
- **VoWiFi engine built for ARMv8.0**, so that one program serves both routers.

### Tested so far

- **This version has not been run on an NX620v yet.** The results below for that router are from 0.2.2.
- **Intelbras GX3000:** VoWiFi on 724-11. This version registered. An outgoing call, the hourly renewal and the return of the line after a restart were seen with the previous package. Incoming calls are not tested.
- **NX620v, VoLTE:** calls worked on networks 724-11, 724-77, 724-03 (with G.722 RTP), and 724-10 (5G SA with automatic EPS Fallback to LTE and Fast Return to 5G SA). On network 724-02, an outgoing call worked since 0.2.2; incoming calls were not tested there.
- **NX620v, VoWiFi:** calls and incoming SMS worked on 724-11. Network 724-77 refused the line.
- **Not proven:** sending SMS. The carrier accepted the messages and then reported them as not delivered.

### License and source

GNU AGPL 3.0, with parts under the GNU GPL 3.0. Each package carries the license texts and names the exact commit it was built from. The source is this repository, at this tag.

`SHA256SUMS.txt` has the checksums.
