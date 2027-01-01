// Writes the configuration of the three programs from UCI, the modem and the SIM.
// Exits 1 while something is missing, 3 without a SIM card, 4 when it wants its PIN and 5 when the
// modem does not answer. Never prints identifiers.
'use strict';
import { readfile, writefile, popen } from 'fs';
import { cursor } from 'uci';
const R = getenv('VOWIFI_RUN') || '/var/run/vowifi';
const ubus = require('ubus').connect();

function fail(why, code) { warn(why + '\n'); exit(code || 1); }
function at(cmd) {
	let r = ubus.call(getenv('VOWIFI_AT') || 'at-daemon', 'sendat', { at_port: '/dev/wwan0at0', at_cmd: cmd, timeout: 5 });
	return r?.response || '';
}
function first(text, re) { let m = match(text, re); return m ? m[1] : null; }
function secret(name) { // kept while the router is on, so that one program can restart alone
	let s = trim(readfile(R + '/' + name) || '');
	if (length(s) == 48) return s;
	let p = popen("head -c 24 /dev/urandom | hexdump -v -e '1/1 \"%02x\"'", 'r');
	s = trim(p.read('all')); p.close();
	if (length(s) != 48) fail('no random numbers');
	writefile(R + '/' + name, s);
	return s;
}

let c = cursor().get_all('vowifi', 'main') || fail('no configuration');
let ip = ubus.call('network.interface.lan', 'status')?.['ipv4-address']?.[0]?.address;
if (!ip) fail('the LAN has no address yet');
// One light question first. Asking an empty slot for the data of the card, again and again, comes
// before a modem that stops answering (seen on SIM 2 of the GX3000).
let pin = at('AT+CPIN?');
if (!match(pin, /READY/)) {
	if (match(pin, /SIM P[IU][NK]/)) fail('the SIM wants its PIN', 4);
	if (match(pin, /ERROR/)) fail('there is no SIM card in the slot that the modem uses', 3);
	fail('the modem does not answer', 5);
}
let imei = match(at("AT+CGSN"), /[0-9]{15}/)?.[0];
let imsi = match(at('AT+CIMI'), /[0-9]{15}/)?.[0];
let raw = first(at('AT+CRSM=176,12258,0,0,10'), /\+CRSM: *144, *0, *"([0-9A-Fa-f]{20})"/);
if (!imei || !imsi || !raw) fail('the modem or the SIM is not ready');
let iccid = '';
for (let i = 0; i < 20; i += 2) iccid += substr(raw, i + 1, 1) + substr(raw, i, 1);
iccid = replace(iccid, /[Ff]+$/, '');

let mcc = substr(imsi, 0, 3), mnc = substr(imsi, 3, 2); // two digits in Brazil
let realm = sprintf('mnc0%s.mcc%s', mnc, mcc);
let epdg = c.epdg || `epdg.epc.${realm}.pub.3gppnetwork.org`;
let token = secret('token-ipc');
let port = '127.0.0.1:39002';

writefile(R + '/config.json', sprintf('%J', {
	line_id: 'line1', provider_id: 'native', device_id: 'router',
	ipc: { listen: '127.0.0.1:39001', token, state_path: R + '/operations.db' },
	agent: { broker_url: `http://${port}/v1/agent/aka`, broker_token: secret('token-agent'), card_id: iccid },
	core: { registration_url: `http://${port}/v1/media/providers`, registration_token: secret('token-core') },
	sim: { imsi, mcc, mnc, imei },
	network: { epdg_address: epdg },
	ims: { access_network_info: 'IEEE-802.11', aka_app_preference: 'usim' }
}));
let sip = {
	listen: `${ip}:${c.port || 5062}`, user: c.user || 'casa', password: c.password || '',
	engine: 'http://127.0.0.1:39001', token, register: true,
	max_call_minutes: +(c.max_call_minutes || 120), international: c.international == '1'
};
if (c.area_code) sip.area_code = c.area_code;
if (length(c.service_number)) {
	sip.service_numbers = type(c.service_number) == 'array' ? c.service_number : [ c.service_number ];
	sip.service_context = `ims.${realm}.3gppnetwork.org`;
}
writefile(R + '/sip.json', sprintf('%J', sip));
writefile(R + '/curlrc', `header = "Authorization: Bearer ${token}"\n`);
writefile(R + '/epdg', epdg + '\n');
writefile(R + '/carrier', mcc + mnc + '\n');
