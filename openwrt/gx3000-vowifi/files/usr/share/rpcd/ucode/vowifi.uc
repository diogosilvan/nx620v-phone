'use strict';
import { popen, readfile, stat } from 'fs';
import { cursor } from 'uci';
const R = getenv('VOWIFI_RUN') || '/var/run/vowifi';
const SMS = getenv('VOWIFI_SMS') || '/etc/vowifi/sms.jsonl';
const ubus = require('ubus').connect();

function run(cmd) { let p = popen(cmd, 'r'); if (!p) return ''; let o = p.read('all'); p.close(); return o || ''; }
function parse(text) { try { return json(text); } catch (e) { return null; } }
function layer(l) { return { ok: l?.available == true, code: l?.code }; }

const methods = {
	status: { call: function() {
		let out = { enabled: cursor().get('vowifi', 'main', 'enabled') == '1', programs: {} };
		let inst = ubus.call('service', 'list', { name: 'vowifi' })?.vowifi?.instances;
		for (let n in [ 'bridge', 'engine', 'sip' ]) out.programs[n] = inst?.[n]?.running == true;
		out.ip = ubus.call('network.interface.lan', 'status')?.['ipv4-address']?.[0]?.address;
		out.carrier = trim(readfile(R + '/carrier') || '');
		out.waiting = trim(readfile(R + '/waiting') || '');
		// Without a card the modem has nothing to tell, and the question would only keep it busy.
		let reg = length(out.waiting) ? '' : ubus.call('at-daemon', 'sendat', { at_port: '/dev/wwan0at0', at_cmd: 'AT+CIREG?', timeout: 2 })?.response || '';
		out.modem_voice = match(reg, /\+CIREG: *[0-9],1/) != null;
		let s = stat(R + '/curlrc') ? parse(run(`curl -s -m 2 -K ${R}/curlrc http://127.0.0.1:39001/v1/status`)) : null;
		if (s?.runtime) {
			let h = s.runtime.health;
			out.line = {
				condition: s.runtime.condition, code: s.runtime.code,
				registered: h?.ims_registered == true, expires: h?.ims_expires_at,
				tunnel: layer(s.tunnel), ims: layer(s.ims), voice: layer(s.voice), messaging: layer(s.messaging),
				call: s.active_call?.condition || (s.pending_incoming_call ? 'incoming' : null)
			};
		}
		return out;
	} },
	sms: { call: function() {
		let list = [];
		for (let l in split(readfile(SMS) || '', '\n')) {
			let m = length(l) ? parse(l) : null;
			if (m?.id) push(list, { at: m.at, from: m.from, text: m.text });
		}
		return { messages: reverse(slice(list, -100)) };
	} },
	log: { call: function() {
		let lines = split(trim(run('logread -e vowifi-phone')), '\n');
		// Long runs of digits would be phone numbers or identifiers.
		return { lines: map(slice(lines, -150), (l) => replace(l, /[0-9]{8,}/g, '(oculto)')) };
	} },
	restart: { call: function() {
		if (cursor().get('vowifi', 'main', 'enabled') != '1') return { ok: false };
		system('/etc/init.d/vowifi restart </dev/null >/dev/null 2>&1 &');
		return { ok: true };
	} }
};
return { vowifi: methods };
