# Router Phone

A phone line **inside your 5G router**, the TP-Link NX620v or the Intelbras GX3000 with OpenWrt: calls through any SIP app, IP phone or PBX in your home, using the SIM that is already in the router.

> **Experimental, no warranty, use at your own risk. Never rely on it for emergency calls:** `mdd-sip` refuses emergency numbers. Calls are charged according to your plan. Not affiliated with TP-Link, Intelbras or any carrier.

On the NX620v, it is an optional component of [NX620v Suite](https://github.com/londresarthur/nx620v-suite), kept apart because of its size and license: the panel downloads, configures and watches it. On the GX3000, it is an [OpenWrt package](openwrt/gx3000-vowifi) with its own page.

```text
                    ┌─ mdd-volte ── the router's own modem ── VoLTE ──────── carrier
SIP app ── mdd-sip ─┤
                    └─ mdd-vowifi ─ IPsec tunnel over the internet, VoWiFi ─ carrier
                          └─ mdd-aka-at ── AT or QMI ───── SIM
```

Everything is in one file, `mdd-phone`, which has four programs:

| Program | What it does | Guide |
|---|---|---|
| `mdd-sip` | SIP extension with G.722, PCMA and PCMU | [SIP extension](docs/SIP_EXTENSION.md) |
| `mdd-volte` | Uses the calls of the router's modem. The recommended path, only on the NX620v. | [VoLTE line](docs/VOLTE_LINE.md) |
| `mdd-vowifi` | VoWiFi engine: a backup for VoLTE on the NX620v, and the only path on the GX3000 | [Changes](docs/CHANGES.md) |
| `mdd-aka-at` | Connects the engine to the SIM, and stores received SMS | [AT SIM bridge](docs/AT_SIM_BRIDGE.md) |

Only one path is registered at a time.

`mdd-phone` acts as the program whose name it is called by, as with a symbolic link, or whose name is the first argument: `mdd-phone mdd-sip CONFIG.json`. Each one still runs in its own process.

## Install

Get the files from the [latest release](https://github.com/diogosilvan/router-phone/releases/latest).

| Router | VoLTE | VoWiFi | How to install |
|---|---|---|---|
| **TP-Link NX620v** | yes | yes | In the **Phone** tab of [NX620v Suite](https://github.com/londresarthur/nx620v-suite), which downloads the version it was made for. Versions up to 2.2.1 install 0.2.x. |
| **Intelbras GX3000** with OpenWrt | no: the voice never reaches the processor | yes | Copy `gx3000-vowifi-*.apk` to the router and run `apk add --allow-untrusted --no-network FILE`. See the [package guide](openwrt/gx3000-vowifi). |

The programs are the same. `mdd-aka-at` recognizes the router and chooses how to reach the SIM.

## Status

Tested in December 2026 and January 2027 with Brazilian carriers. On the NX620v:

| Network | VoLTE | VoWiFi |
|---|---|---|
| 724-11 | calls in both directions | calls in both directions, SMS received |
| 724-10 | calls worked (5G SA with EPS Fallback to LTE and Fast Return to 5G SA) | not tested |
| 724-03 | outgoing call worked with G.722 RTP audio | not tested |
| 724-77 | calls worked | refused by the carrier |
| 724-02 | outgoing call worked since 0.2.2; incoming not tested | server not found in public DNS |

- **0.3.4 on the NX620v:** on 724-11, calls worked in both directions over both paths, with audio both ways, for 8 to 20 seconds each. The calls on the other networks were made with 0.2.2 and older.
- **With VoWiFi, a call started less than about 5 seconds after the previous one may get a busy signal**, because the carrier can be slow to confirm the end of the call.
- **Sending SMS is not proven:** a carrier accepted the messages and then reported them as not delivered.
- **Longest test on the NX620v:** 70 minutes, over VoWiFi.
- **Key renewal requested by the carrier is refused** in VoWiFi. If the carrier then closes the tunnel, the line connects again.
- **Intelbras GX3000:** VoWiFi only, tested on 724-11. Calls worked in both directions; the incoming one lasted 17 seconds. The line stayed registered for over 8 hours.
- **`mdd-volte` works only on the NX620v**, because it uses that router's modem commands and sound device.

## Build

Releases carry `mdd-phone`, which needs the AMR codecs as static libraries. [The release workflow](.github/workflows/release.yml) has the complete recipe: it fetches the compiler and the codecs, checks their hashes, runs the tests, builds and packs.

For development, three of the programs build alone with Go 1.26.3 or newer:

```sh
cd providers/vowifi-go
for p in mdd-sip mdd-volte mdd-aka-at; do
  CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -o $p ./cmd/$p
done
```

To publish a version, push a tag such as `v0.3.4`. The result is a release with one file for each router and their checksums, which NX620v Suite then needs.

## Layout

The folders and module names are the same as in [mdd-sim-gateway](https://github.com/diogosilvan/mdd-sim-gateway), so fixes can be compared and moved in both directions.

| Folder | Content |
|---|---|
| `providers/vowifi-go` | the four programs (`internal/program`) and the VoWiFi provider |
| `providers/vowifi-go/upstream/vowifi-go` | modified copy of [vowifi-go](https://github.com/boa-z/vowifi-go) |
| `go-runtime` | shared packages: local API, media and state |
| `tools` | codec build and packaging |
| `openwrt` | package and page for the Intelbras GX3000 |

The complete gateway, with its server, web interface and agents, is not here.

## Privacy

Configuration files hold the identity of the line and access tokens. Keep them private (mode `0600`) and never publish them. Use the real IMEI of the device, and only your own line.

## License

`providers/vowifi-go` is AGPL-3.0-only, and `go-runtime` is GPL-3.0-only. The programs combine both, as section 13 of these licenses allows. See [NOTICE](NOTICE), [LICENSE](LICENSE), the [AGPL text](providers/vowifi-go/upstream/vowifi-go/LICENSE) and the [notices of the original projects](docs/upstream-notices).

Thanks to the authors of [mdd-sim-gateway](https://github.com/MddIdd/mdd-sim-gateway), its [Go version](https://github.com/lovitus/mdd-sim-gateway) and [vowifi-go](https://github.com/boa-z/vowifi-go), on which all of this depends.
