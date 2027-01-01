> **Experimental. No warranty. Use it at your own risk.** This is not an emergency phone: numbers such as 190, 192 and 193 are refused. Calls go through your line and may be charged. Not affiliated with TP-Link or with any carrier.

Programs for the TP-Link NX620v (ARM64 Linux). They are downloaded and checked by the **Phone** tab of [NX620v Suite](https://github.com/diogosilvan/nx620v-suite/tree/feat/vowifi), which is still a development branch. You do not need to download them by hand.

| Package | Programs | What it does |
|---|---|---|
| `nx620v-phone` | `mdd-sip`, `mdd-volte` | SIP extension on your home network, over the modem's own VoLTE. Recommended path. |
| `nx620v-vowifi` | `mdd-vowifi`, `mdd-aka-at` | Optional backup: the same extension over VoWiFi. |

### Tested so far

- **VoLTE:** calls worked on networks 724-11, 724-77, 724-03 (with G.722 RTP), and 724-10 (5G SA with automatic EPS Fallback to LTE and Fast Return to 5G SA).
- **VoWiFi:** calls and incoming SMS worked on 724-11. Network 724-77 refused the line.
- **Not proven:** sending SMS. The carrier accepted the messages and then reported them as not delivered.

### License and source

GNU AGPL 3.0, with parts under the GNU GPL 3.0. Each package carries the license texts and names the exact commit it was built from. The source is this repository, at this tag.

`SHA256SUMS.txt` has the checksums.
