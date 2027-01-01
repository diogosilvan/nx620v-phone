# NX620v Phone

A phone line **inside the TP-Link NX620v 5G router**: calls through any SIP app, IP phone or PBX in your home, using the SIM that is already in the router.

> **Experimental, no warranty, use at your own risk. Never rely on it for emergency calls:** `mdd-sip` refuses emergency numbers. Calls are charged according to your plan. Not affiliated with TP-Link or with any carrier.

These four programs are an optional component of [NX620v Suite](https://github.com/londresarthur/nx620v-suite), kept apart because of their size and license. The panel downloads, configures and watches them.

```text
                    ┌─ mdd-volte ── the router's own modem ── VoLTE ──────── carrier
SIP app ── mdd-sip ─┤
                    └─ mdd-vowifi ─ IPsec tunnel over the internet, VoWiFi ─ carrier
                          └─ mdd-aka-at ── AT commands ── SIM
```

| Package | Program | What it does | Guide |
|---|---|---|---|
| **phone** | `mdd-sip` | SIP extension with G.722, PCMA and PCMU | [SIP extension](docs/SIP_EXTENSION.md) |
| | `mdd-volte` | Uses the calls of the router's modem. The recommended path. | [VoLTE line](docs/VOLTE_LINE.md) |
| **vowifi** (optional) | `mdd-vowifi` | VoWiFi engine, a backup for VoLTE | [Changes](docs/CHANGES.md) |
| | `mdd-aka-at` | Connects the engine to the SIM, and stores received SMS | [AT SIM bridge](docs/AT_SIM_BRIDGE.md) |

Only one path is registered at a time.

The four programs also exist as a single file, `mdd-phone`. It acts as the program whose name it is called by, as with a symbolic link, or whose name is the first argument: `mdd-phone mdd-sip CONFIG.json`. Each one still runs in its own process.

## Status

Tested in December 2026 and January 2027 on the NX620v, with Brazilian carriers:

| Network | VoLTE | VoWiFi |
|---|---|---|
| 724-11 | calls in both directions | calls in both directions, SMS received |
| 724-10 | calls worked (5G SA with EPS Fallback to LTE and Fast Return to 5G SA) | not tested |
| 724-03 | outgoing call worked with G.722 RTP audio | not tested |
| 724-77 | calls worked | refused by the carrier |
| 724-02 | outgoing call worked since 0.2.2; incoming not tested | server not found in public DNS |

- **Sending SMS is not proven:** a carrier accepted the messages and then reported them as not delivered.
- **Longest test:** 70 minutes, over VoWiFi. Several hours have not been tested.
- **Key renewal requested by the carrier is refused** in VoWiFi. If the carrier then closes the tunnel, the line connects again.
- **Intelbras GX3000:** VoWiFi only, tested on 724-11 with outgoing calls. Incoming calls are not tested yet.
- **`mdd-volte` works only on the NX620v**, because it uses that router's modem commands and sound device.

## Routers

The same programs run on both. `mdd-aka-at` recognizes the router and chooses how to reach the SIM.

| Router | VoLTE | VoWiFi | Installation |
|---|---|---|---|
| TP-Link NX620v | yes | yes | the panel of NX620v Suite |
| Intelbras GX3000 with OpenWrt | no: the voice never reaches the processor | yes | [OpenWrt package](openwrt/gx3000-vowifi) with its own page |

## Build

Go 1.26.3 or newer. Three programs need nothing else:

```sh
cd providers/vowifi-go
for p in mdd-sip mdd-volte mdd-aka-at; do
  CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -o $p ./cmd/$p
done
```

`mdd-vowifi` also needs the AMR codecs, as static libraries. [The release workflow](.github/workflows/release.yml) has the complete recipe: it fetches the compiler and the codecs, checks their hashes, runs the tests, builds and packs.

To publish a version, push a tag such as `v0.2.1`. The result is a pre-release with both packages and their checksums, which the panel then needs.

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
