# Changes from the original projects

Base: `lovitus/mdd-sim-gateway` at `b857dc2`. Changes made in December 2026. Each item below is one commit, with its tests, so it can be reviewed or reused on its own.

"Seen on a carrier" means observed on one line of one Brazilian carrier (724-11). "Simulated" means tested against a simulated carrier only. Paths are relative to `providers/vowifi-go`.

## Tunnel

### NAT detection is always announced
- **Files:** `internal/swuruntime/bootstrap.go`
- **Problem:** without the two NAT detection notifications, the carrier's gateway may send ESP packets outside UDP. They do not cross carrier-grade NAT, and the provider can only read ESP inside UDP. The tunnel opened, but nothing came back.
- **Result:** seen on a carrier. Registration got no answer before the change and succeeded after it.

### Empty inner DNS addresses are ignored
- **Files:** `internal/swuruntime/carrier.go`
- **Problem:** the carrier returned `::` as its DNS server, and the provider treated that as an error and gave up.
- **Result:** seen on a carrier.

### Tunnel teardown is retransmitted
- **Files:** `upstream/vowifi-go/engine/swu/ike_tunnel_manager.go`, `internal/service/upstream.go`, `internal/service/backend.go`
- **Problem:** one lost packet left the tunnel open at the carrier, and every shutdown failure had the same description.
- **Change:** the same packet is sent up to three times. The log line `runtime_close deregister= inbound= tunnel=` names the step that failed, without addresses or identities.
- **Result:** packet loss was simulated. The log line was used on a carrier.

### One bad packet no longer closes the tunnel
- **Files:** `internal/provider/provider.go`
- **Problem:** a repeated, damaged or unexpected ESP packet was treated as a failure of the whole tunnel. Networks repeat and damage packets routinely. RFC 4303, 3.4 requires the receiver to discard them.
- **Change:** the packet is discarded and counted. Real tunnel failures still close it.
- **Result:** simulated. This is a possible cause of the tunnel loss seen on a carrier after 63 minutes, not a confirmed one. With this and the next change, a 70-minute test on the same carrier passed.

### Short network outages no longer close the tunnel
- **Files:** `internal/outerudp/transport.go`
- **Problem:** a single "network unreachable", "host unreachable" or "connection refused" error on the UDP socket closed an established tunnel. A mobile connection can report these for a moment while it changes cells.
- **Change:** once the tunnel is established, such an error counts as a lost packet. The existing liveness check still decides when the tunnel is dead. Before that point, errors fail at once, as before.
- **Result:** simulated. Also a possible cause of the same loss.

### The reason for a tunnel loss is logged
- **Files:** `internal/service/upstream.go`, `internal/swupeer/peer_ike.go`
- **Change:** `tunnel_closed cause=` names the reason. `peer_ike_request` reports a refused key renewal or a request that ends the tunnel. Neither contains addresses or identities.
- **Result:** the 70-minute test on a carrier ended without a tunnel loss, so the log line has only been seen in tests.

## Registration

### New security parameters when re-registering
- **Files:** `upstream/vowifi-go/runtimehost/voiceclient/voiceclient.go`
- **Problem:** 3GPP TS 24.229 (5.1.1.4.2 and 5.1.1.6.2) requires new SPIs and a new protected client port in each REGISTER sent over an existing security association. The provider repeated the old ones.
- **Result:** seen on a carrier. Deregistration was refused with status 500 before the change and accepted after it.

### Earlier renewal, and one retry of a lost deregistration
- **Files:** `upstream/vowifi-go/runtimehost/imsregistrar.go`
- **Change:** the line is renewed 600 seconds before a registration longer than 1200 seconds expires, or halfway through a shorter one (TS 24.229, 5.1.1.4.1). A deregistration that gets no answer is repeated once. A refusal is never repeated.
- **Result:** two renewals, in separate tests, were accepted by a carrier. The retry is simulated.

## Calls

### Carrier call identifiers are translated
- **Files:** `internal/service/upstream.go`
- **Problem:** an incoming call identified as `token@host`, which is common, made the whole status response invalid.
- **Change:** the local API shows a stable derived identifier and maps it back when the call is answered or rejected.
- **Result:** incoming calls were answered on a carrier. The translation itself has a unit test.

### A call ends when its tunnel does
- **Files:** `internal/service/call.go`, `internal/service/backend.go`
- **Problem:** after the tunnel closed, the provider waited forever for a hangup confirmation that could no longer arrive. The call it kept blocked every recovery of the line.
- **Change:** if the tunnel is closed or was declared dead, the call is released locally and the log says that the carrier did not confirm it. With a working tunnel, confirmation is still required.
- **Result:** the problem was seen on a carrier. The change is simulated.

### An incoming call that no longer exists is released
- **Files:** `upstream/vowifi-go/runtimehost/voicehost/ims_inbound_wire.go`, `internal/ims/inbound_media_call.go`, `internal/ims/media_call.go`
- **Problem:** a carrier answered the hangup of an incoming call with 487, and every later attempt with 481 (the call does not exist). The provider already treated 481 as the end of an outgoing call, but not of an incoming one. It repeated the hangup for 16 minutes and kept the line busy.
- **Change:** 481 ends the call in both directions, as RFC 3261, 15.1.1 requires. Any other refusal is still tried again.
- **Result:** the problem was seen on a carrier. The change is simulated.

### A line that lost its tunnel is always closed locally
- **Files:** `internal/usernet/stack.go`, `cmd/mdd-sip/inbound.go`
- **Problem:** when the network changed, signing off used the whole deadline. The local stack was then asked to close with no time left, and reported itself as still in use. Every later start was refused with `runtime_busy`, until the programs were restarted.
- **Change:** the local stack has its own short deadline to finish. As a second protection, `mdd-sip` closes the old line again when a start is refused with `runtime_busy`.
- **Result:** the problem was seen on a carrier, after a switch from 5G to 4G. The change is simulated.

### Audio stops as soon as the call is hung up
- **Files:** `internal/ims/media_call.go`, `internal/ims/inbound_media_call.go`, `internal/browsermedia/handler.go`, `internal/service/call.go`, `upstream/vowifi-go/runtimehost/voiceclient/wire_flow.go`
- **Problem:** the microphone stayed open until the carrier confirmed the hangup, which took about 3.5 seconds.
- **Change:** follows RFC 3261, 15.1.1. `call_end` and `sip_bye` log how long the confirmation took.
- **Result:** the behaviour is simulated. The delay was seen on a carrier.

### Comfort noise while the other person is silent
- **Files:** `internal/media/bridge.go`, `internal/media/amrnb_opencore.go`, `internal/media/amrwb_opencore.go`
- **Problem:** a mobile phone stops sending speech during silence and sends one update every 160 ms. Playing only those updates sounded choppy.
- **Change:** the codec's own comfort noise fills the gaps, for at most one second without packets. `call_media` and `call_rates` log totals at the end of a call.
- **Result:** seen on a carrier. The sound was choppy before the change and clean after it.

### 16 kHz audio for media clients
- **Files:** `internal/media/wideband.go`, `internal/media/bridge.go`, `internal/media/amrwb_opencore.go`, `internal/browsermedia/handler.go`, `internal/ims/media_call.go`, `internal/ims/inbound_media_call.go`
- **Problem:** AMR-WB calls were always reduced to 8 kHz.
- **Change:** a client that sends `"sample_rate": 16000` in `browser.media.hello` exchanges 20 ms frames of 640 bytes. Narrowband calls are converted. Clients that do not ask keep the 320-byte frames.
- **Result:** simulated. A 5.5 kHz tone, which 8 kHz audio cannot carry, crosses the whole path.

## New programs

- **`cmd/mdd-aka-at`:** [AT SIM bridge](AT_SIM_BRIDGE.md). Used on a carrier under an earlier name; the version here has the same logic, translated and with a configurable AT program.
- **`cmd/mdd-sip`:** [SIP extension](SIP_EXTENSION.md). Used with an Android phone on a carrier, over VoWiFi and VoLTE, and with G.722 RTP on an outgoing VoLTE call (724-03).
- **`cmd/mdd-volte` (`internal/volte/provision.go`, `internal/volte/line.go`):** [VoLTE line](VOLTE_LINE.md). Provisions the minimal MediaTek IMS NVRAM keys (`voice_support=1`, `sms_support=1`, `mncmcc_pass_flag=0`, `nw_vops_rule=0`, `user_agent="TP-Link NX620v"` replacing `"VoLTE/WFC UA"`, and carrier-aware `UA_net_ipsec` with a `1`/`0` fallback for unknown networks, tried once per SIM). Seen on carriers 724-03 (VoLTE + G.722 RTP) and 724-10 (5G SA with EPS Fallback to VoLTE and Fast Return).

## Separate repository

The four programs were first developed in [diogosilvan/mdd-sim-gateway](https://github.com/diogosilvan/mdd-sim-gateway), up to commit `d23bcba`. This repository keeps only the packages they use, with their tests. Two tests of the Android agent's file formats were left out, because the agent is not here. At the split, `mdd-sip`, `mdd-volte` and `mdd-aka-at` built from both places were identical, and the code of `mdd-vowifi` was the same. Since then, `mdd-sip` sets the logger of its SIP library once, at start, because several extensions in one process (as in the tests) wrote to it at the same time. That was the only data race that `go test -race` found here. A test of `vowifi-go` that could block forever on a slow computer also got more time.

## 0.2.2

- **`cmd/mdd-sip`:** new option `international`, off by default, to call numbers of other countries dialed with `+`. Simulated only.
- **`cmd/mdd-volte`:** a carrier that never accepts the line no longer makes the modem restart its radio and write its settings on every attempt. The IPsec fallback runs once per SIM, and its previous value is put back if it does not help. The fallback was only simulated. With these settings, 724-02 registered in about 7 seconds on a router where it had not registered in 45, and an outgoing call had audio in both directions.

## 0.3.0: two routers

- **`cmd/mdd-aka-at`:** `-at auto`, now the default, recognizes the Intelbras GX3000 by its device tree and reaches its SIM over QMI. Everything else, including an explicit `-at`, works as before. The log line `ready` names the router.
- **`cmd/mdd-sip`:** new options `service_numbers` and `service_context`, for the customer service of carriers. A refused call now logs the reason, with long numbers masked.
- **Release workflow:** `mdd-vowifi` is built for ARMv8.0 instead of 8.2. The processor of the GX3000 (Cortex-A53) stopped with "illegal instruction" before.
- **`openwrt/gx3000-vowifi`:** service, LuCI page and package for the GX3000.
- **Result:** registration and outgoing calls seen on a carrier (724-11): registration with this version, and an outgoing call with a shell version of the same QMI requests. Not yet run on an NX620v.

## 0.3.1: one program

- **`cmd/mdd-phone`:** the four programs in one file, because they share almost all of their code. Their code moved from `cmd/mdd-*` to `internal/program`, without changes. `cmd/mdd-*` still builds each one alone, but they are no longer released.
- **Packages:** `gx3000-vowifi` now carries `mdd-phone`. The new `nx620v-all` has it too and replaces `nx620v-phone` and `nx620v-vowifi`. The panel of the NX620v must change to use it, running `mdd-phone NAME ARGUMENTS`; until then it stays on 0.2.2.
- **Result:** on a GX3000, 6.5 MB installed instead of 13.7 MB. It was updated over 0.3.0 and registered on a carrier (724-11), where an outgoing call worked. Incoming calls and the NX620v are not tested yet.

## 0.3.2: wait for the SIM without pressing the modem

- **GX3000:** while there is no SIM card, the service asks the modem one light question, at intervals of up to two minutes, instead of reading the card every ten seconds. On SIM 2, which was empty, the modem had stopped answering. The page says when the card is missing, wants its PIN or the modem does not answer.

## 0.3.3: answered calls no longer stop the engine on the GX3000

- **AMR codecs for ARMv8.0:** they were built for the Cortex-A55 of the NX620v. One instruction of ARMv8.2 in the AMR-NB decoder (`fneg v3.8h`) stopped the engine with SIGILL on the Cortex-A53 of the GX3000. Two answered incoming calls showed it. Every GX3000 package from 0.2.2 to 0.3.2 used those codecs.
- **Result:** an incoming call on a GX3000 (724-11) lasted 17 seconds with AMR-NB, without lost packets.
- **Test:** the release now runs the audio tests on an emulated Cortex-A53, and does not reuse the cache of Go, which does not notice new codecs.

## Tests

```sh
cd providers/vowifi-go
go test ./cmd/... ./internal/...
(cd upstream/vowifi-go && go test ./engine/swu ./runtimehost/...)
```

Several tests need cgo and the AMR libraries. On Windows, `TestBoltOperationStoreRepairsFileMode` and `TestLoadConfigRequiresStrictJSONAndPrivateFile` also fail in the original project, because they check Unix file permissions.

## Package for the NX620v

`tools/package-nx620v.py` writes `nx620v-all`, with `mdd-phone`: the four programs in one file.

It carries the licenses of what is linked into the program and names the commit it was built from.

## 0.3.4: new name

- **Repository:** `nx620v-phone` is now `router-phone`, because it serves two routers. Old links lead to the new address. The package names stay the same.
- **Releases** are no longer marked as pre-releases. The project is still experimental.
- **Programs:** no change since 0.3.3.
- **Result:** on an NX620v, 0.3.3 registered on a carrier (724-11) over VoLTE and over VoWiFi, and a phone connected to the extension. With 0.3.4, calls worked in both directions over both paths, with audio both ways, for 8 to 20 seconds each.
