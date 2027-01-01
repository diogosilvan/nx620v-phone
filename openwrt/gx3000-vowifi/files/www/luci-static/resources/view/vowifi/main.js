'use strict';
'require view';
'require form';
'require poll';
'require rpc';
'require ui';
'require uci';

const callStatus = rpc.declare({ object: 'vowifi', method: 'status', expect: {} });
const callSms = rpc.declare({ object: 'vowifi', method: 'sms', expect: { messages: [] } });
const callLog = rpc.declare({ object: 'vowifi', method: 'log', expect: { lines: [] } });
const callRestart = rpc.declare({ object: 'vowifi', method: 'restart', expect: { ok: false } });

const carriers = { '72406': 'Vivo', '72410': 'Vivo', '72411': 'Vivo', '72423': 'Vivo', '72402': 'TIM', '72403': 'TIM', '72404': 'TIM', '72405': 'Claro' };

function when(text) {
	const d = new Date(text);
	return isNaN(d) ? '-' : d.toLocaleString('pt-BR');
}

const waiting = {
	no_card: 'O modem não encontrou um cartão no SIM em uso. Confira o chip e se o modem está no SIM 1. Depois, clique em Reiniciar a linha.',
	pin: 'O chip está pedindo o PIN. Desative o PIN do chip para usar o telefone SIP.',
	modem: 'O modem não está respondendo. Se continuar assim por alguns minutos, reinicie o roteador.'
};

/* One sentence for the whole line, and the color that goes with it. */
function summary(s) {
	const p = s.programs || {}, l = s.line;
	if (!s.enabled)
		return [ 'notice', 'Desligado. As ligações estão com o modem e a porta RJ-11.' ];
	if (!p.bridge && !p.engine && !p.sip)
		return [ 'danger', 'Ligado na configuração, mas os programas não estão rodando. Veja o registro.' ];
	if (!l && waiting[s.waiting])
		return [ 'danger', waiting[s.waiting] ];
	if (!l)
		return [ 'warning', 'Iniciando: esperando o modem, o chip ou a internet.' ];
	if (l.registered && l.voice.ok && !p.sip)
		return [ 'danger', 'A linha está registrada, mas o servidor SIP não está rodando. Veja o registro.' ];
	if (l.registered && l.voice.ok)
		return [ 'success', 'Pronto para ligar e receber chamadas.' ];
	return [ 'warning', 'Conectando à operadora. Se demorar mais de alguns minutos, veja o registro.' ];
}

const callNames = { incoming: 'Chamada chegando' };

function statusRows(s) {
	const l = s.line, yes = (v) => v ? 'Sim' : 'Não';
	const rows = [
		[ 'Operadora do chip', s.carrier ? (carriers[s.carrier] || s.carrier) : '-' ],
		[ 'Túnel com a operadora', l ? (l.tunnel.ok ? 'Conectado' : 'Desconectado') : '-' ],
		[ 'Linha registrada', l ? yes(l.registered) : '-' ],
		[ 'Registro válido até', l && l.registered && l.expires ? when(l.expires) : '-' ],
		[ 'Chamada agora', l && l.call ? (callNames[l.call] || 'Em andamento') : 'Nenhuma' ],
		[ 'Voz do modem (RJ-11)', s.modem_voice ? 'Ligada' : 'Desligada' ]
	];
	return rows.map((r) => E('tr', { 'class': 'tr' }, [
		E('td', { 'class': 'td left', 'width': '33%' }, [ r[0] ]), E('td', { 'class': 'td left' }, [ r[1] ])
	]));
}

return view.extend({
	load: function() {
		return Promise.all([ callStatus().catch(() => ({})), callSms().catch(() => []), callLog().catch(() => []), uci.load('vowifi') ]);
	},

	showStatus: function(s) {
		const [ kind, text ] = summary(s), nodes = [ E('div', { 'class': 'alert-message ' + kind }, [ text ]) ];
		if (s.enabled && s.line && s.line.registered && s.modem_voice)
			nodes.push(E('div', { 'class': 'alert-message warning' }, [ 'O modem também está registrado para voz, e a operadora pode dividir as chamadas entre os dois. Clique em Reiniciar a linha.' ]));
		nodes.push(E('table', { 'class': 'table' }, statusRows(s)));
		return nodes;
	},

	showSms: function(list) {
		if (!list.length)
			return E('em', {}, [ 'Nenhuma mensagem recebida por VoWiFi.' ]);
		return E('table', { 'class': 'table' }, [ E('tr', { 'class': 'tr table-titles' }, [
			E('th', { 'class': 'th' }, [ 'Recebida em' ]), E('th', { 'class': 'th' }, [ 'De' ]), E('th', { 'class': 'th' }, [ 'Mensagem' ])
		]) ].concat(list.map((m) => E('tr', { 'class': 'tr' }, [
			E('td', { 'class': 'td' }, [ when(m.at) ]), E('td', { 'class': 'td' }, [ m.from || '-' ]),
			E('td', { 'class': 'td', 'style': 'white-space:pre-wrap;overflow-wrap:anywhere' }, [ m.text || '' ])
		]))));
	},

	restart: function() {
		return callRestart().then((ok) => {
			ui.addNotification(null, E('p', {}, [ ok ? 'A linha está reiniciando. Leva cerca de um minuto.' : 'Ligue o telefone SIP antes de reiniciar a linha.' ]), ok ? 'info' : 'warning');
		});
	},

	render: function(data) {
		const [ status, sms, log ] = data, ip = status.ip || 'endereço do roteador';
		const statusBox = E('div', {}, this.showStatus(status));
		const smsBox = E('div', {}, [ this.showSms(sms) ]);
		const logBox = E('pre', { 'style': 'max-height:32em;overflow:auto;white-space:pre-wrap' }, [ log.join('\n') || 'Sem registros.' ]);

		const m = new form.Map('vowifi', 'Telefone SIP',
			'Usa o número do chip em um aplicativo ou telefone SIP da rede local, por meio do VoWiFi da operadora.');
		const s = m.section(form.NamedSection, 'main', 'vowifi');
		s.tab('status', 'Situação');
		s.tab('settings', 'Configuração');
		s.tab('app', 'Dados para o aplicativo');
		s.tab('sms', 'SMS recebidos');
		s.tab('log', 'Registro');
		let o;

		const box = (tab, name, node) => {
			const b = s.taboption(tab, form.DummyValue, name);
			b.render = () => node;
		};

		box('status', '_status', E('div', {}, [ statusBox,
			E('button', { 'class': 'btn cbi-button cbi-button-action', 'click': ui.createHandlerFn(this, 'restart') }, [ 'Reiniciar a linha' ]),
			E('p', { 'class': 'cbi-section-descr' }, [ 'Reiniciar encerra a chamada em andamento.' ]) ]));

		box('settings', '_warning', E('div', { 'class': 'alert-message warning' }, [
			E('strong', {}, [ 'Não use para emergências. ' ]),
			'O telefone SIP recusa 190, 192, 193 e outros números de emergência. Com ele ligado, a porta RJ-11 não faz nem recebe ligações.' ]));
		o = s.taboption('settings', form.Flag, 'enabled', 'Ligar o telefone SIP', 'Ao desligar, as ligações voltam para o modem e a porta RJ-11.');
		o.rmempty = false;
		o = s.taboption('settings', form.Value, 'user', 'Usuário');
		o.rmempty = false;
		o.validate = (id, v) => /^[A-Za-z0-9._-]{1,32}$/.test(v) || 'Use até 32 letras sem acento, números, ponto, hífen ou sublinhado.';
		o = s.taboption('settings', form.Value, 'password', 'Senha', 'No mínimo 12 caracteres. Não reutilize a senha do roteador.');
		o.password = true;
		o.rmempty = false;
		o.validate = (id, v) => /^[\x21-\x7e]{12,64}$/.test(v) || 'Use de 12 a 64 caracteres, sem espaços nem acentos.';
		o = s.taboption('settings', form.Value, 'port', 'Porta UDP');
		o.datatype = 'range(1024,65535)';
		o.placeholder = '5062';
		o = s.taboption('settings', form.Value, 'area_code', 'DDD', 'Completa números locais discados sem DDD. Opcional.');
		o.placeholder = '11';
		o.validate = (id, v) => !v || /^[1-9][1-9]$/.test(v) || 'Use dois dígitos, sem zero.';
		o = s.taboption('settings', form.DynamicList, 'service_number', 'Números de atendimento liberados', 'Aceita só números da operadora que começam com 103, 105 ou 106, com cinco dígitos.');
		o.validate = (id, v) => !v || /^10[356]\d{2}$/.test(v) || 'Use cinco dígitos, começando com 103, 105 ou 106.';
		o = s.taboption('settings', form.Flag, 'international', 'Permitir chamadas internacionais', 'Só para números discados com +. Podem ter custo alto.');
		o = s.taboption('settings', form.Value, 'max_call_minutes', 'Duração máxima da chamada (minutos)');
		o.datatype = 'range(1,600)';
		o.placeholder = '120';

		const port = uci.get('vowifi', 'main', 'port') || '5062';
		box('app', '_app', E('div', {}, [
			E('p', {}, [ 'No aplicativo, escolha a opção de conta SIP de terceiros. O aparelho precisa estar na rede local.' ]),
			E('table', { 'class': 'table' }, [
				[ 'Usuário', uci.get('vowifi', 'main', 'user') || 'casa' ], [ 'Senha', 'A que está na aba Configuração' ],
				[ 'Servidor ou domínio', ip + ':' + port ], [ 'Transporte', 'UDP' ], [ 'Criptografia de mídia (SRTP)', 'Nenhuma' ], [ 'Codecs', 'G.722, PCMA e PCMU' ]
			].map((r) => E('tr', { 'class': 'tr' }, [ E('td', { 'class': 'td left', 'width': '33%' }, [ r[0] ]), E('td', { 'class': 'td left' }, [ r[1] ]) ]))),
			E('p', {}, [ 'Não abra essa porta para a internet: a chamada entre o aplicativo e o roteador não é criptografada.' ]) ]));
		box('sms', '_sms', smsBox);
		box('log', '_log', logBox);

		poll.add(() => callStatus().then((v) => { statusBox.replaceChildren(...this.showStatus(v)); }).catch(() => {}), 5);
		poll.add(() => Promise.all([ callSms(), callLog() ]).then(([ v, lines ]) => {
			smsBox.replaceChildren(this.showSms(v));
			logBox.textContent = lines.join('\n') || 'Sem registros.';
		}).catch(() => {}), 20);
		return m.render();
	}
});
