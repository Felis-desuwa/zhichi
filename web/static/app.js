// 咫尺远程 网页版主控。协议见 internal/proto/proto.go，输入事件格式见 internal/host/sys_windows.go。
'use strict';

const $ = (id) => document.getElementById(id);
const enc = new TextEncoder();
const LS = {
  get: (k, d) => { try { return JSON.parse(localStorage.getItem('zhichi.' + k)) ?? d; } catch { return d; } },
  set: (k, v) => localStorage.setItem('zhichi.' + k, JSON.stringify(v)),
  del: (k) => localStorage.removeItem('zhichi.' + k),
};

// ---------- 端到端认证（与 Go 端 proto/auth.go 一致） ----------
const KDF_ITER = 100000;
const b64 = (u8) => btoa(String.fromCharCode(...u8));
const unb64 = (s) => Uint8Array.from(atob(s), (c) => c.charCodeAt(0));
const b64url = (u8) => b64(u8).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');

async function deriveKey(deviceId, password) {
  const base = await crypto.subtle.importKey('raw', enc.encode(password), 'PBKDF2', false, ['deriveBits']);
  const bits = await crypto.subtle.deriveBits(
    { name: 'PBKDF2', hash: 'SHA-256', salt: enc.encode('zhichi/v1/' + deviceId), iterations: KDF_ITER }, base, 256);
  return new Uint8Array(bits);
}
async function sign(key, ...parts) {
  const k = await crypto.subtle.importKey('raw', key, { name: 'HMAC', hash: 'SHA-256' }, false, ['sign']);
  return b64url(new Uint8Array(await crypto.subtle.sign('HMAC', k, enc.encode(parts.join('|')))));
}
function fingerprint(sdp) {
  for (const line of sdp.split('\n')) {
    const t = line.trim();
    if (t.startsWith('a=fingerprint:')) return t.slice(14).trim().split(/\s+/).join(' ').toUpperCase();
  }
  return '';
}

// ---------- 视图 ----------
function show(view) {
  for (const v of ['v-login', 'v-devices', 'v-session']) $(v).hidden = v !== view;
}

// ---------- 信令 ----------
const state = { ws: null, token: '', devices: [], wantOnline: false, sess: null, handlers: [] };

function wsURL() {
  return (location.protocol === 'https:' ? 'wss://' : 'ws://') + location.host + '/ws';
}

function login(token) {
  return new Promise((resolve, reject) => {
    const ws = new WebSocket(wsURL());
    let welcomed = false;
    ws.onopen = () => ws.send(JSON.stringify({ t: 'hello', ver: 1, role: 'viewer', token, name: deviceName() }));
    ws.onmessage = (ev) => {
      const m = JSON.parse(ev.data);
      if (!welcomed) {
        if (m.t === 'welcome') { welcomed = true; state.ws = ws; state.token = token; resolve(); }
        else if (m.t === 'error') { reject(new Error(m.err)); ws.close(); }
        return;
      }
      onSignal(m);
    };
    ws.onerror = () => { if (!welcomed) reject(new Error('连不上服务器')); };
    ws.onclose = () => {
      if (state.ws === ws) state.ws = null;
      if (!welcomed) { reject(new Error('服务器断开了连接（口令错误次数过多会被暂时封禁）')); return; }
      setServerState(false);
      if (state.wantOnline) setTimeout(reconnect, 3000);
    };
  });
}

async function reconnect() {
  if (state.ws || !state.wantOnline) return;
  try { await login(state.token); setServerState(true); }
  catch { setTimeout(reconnect, 3000); }
}

function setServerState(ok) {
  const p = $('srv-state');
  p.textContent = ok ? '服务器已连接' : '服务器断开，重连中…';
  p.className = 'pill ' + (ok ? 'ok' : 'warn');
}

function send(m) {
  if (state.ws && state.ws.readyState === 1) state.ws.send(JSON.stringify(m));
}

function deviceName() {
  const ua = navigator.userAgent;
  if (/iPhone/.test(ua)) return 'iPhone 网页版';
  if (/iPad|Macintosh.*Mobile/.test(ua)) return 'iPad 网页版';
  if (/Windows/.test(ua)) return 'Windows 浏览器';
  if (/Mac/.test(ua)) return 'Mac 浏览器';
  return '浏览器';
}

function onSignal(m) {
  if (m.t === 'devices') { state.devices = m.devices || []; renderDevices(); return; }
  const s = state.sess;
  if (m.t === 'error' && s && !s.sid) { s.fail(m.err); return; }
  if (!s || (m.sid && s.sid && m.sid !== s.sid)) return;
  s.onSignal(m).catch((e) => s.fail(e.message || String(e)));
}

// ---------- 设备列表 ----------
function renderDevices() {
  const keys = LS.get('keys', {});
  const ul = $('dev-list');
  ul.textContent = '';
  for (const d of state.devices) {
    const li = document.createElement('li');
    li.innerHTML = '<div class="dn"><span class="dot"></span><span></span></div><div class="id mono"></div><div class="key"></div>';
    li.querySelector('.dn span:last-child').textContent = d.name || '未命名电脑';
    li.querySelector('.id').textContent = 'ID ' + d.id.replace(/(\d{3})(?=\d)/g, '$1 ');
    li.querySelector('.key').textContent = keys[d.id] ? '已保存密码' : '需要输入设备密码';
    li.onclick = () => openConnect(d);
    ul.appendChild(li);
  }
  $('dev-empty').hidden = state.devices.length > 0;
}

function openConnect(dev) {
  const keys = LS.get('keys', {});
  const saved = !!keys[dev.id];
  $('dc-title').textContent = '连接 ' + (dev.name || dev.id);
  $('dc-id').textContent = 'ID ' + dev.id;
  $('dc-pw-wrap').hidden = saved;
  $('dc-saved').hidden = !saved;
  $('i-pw').value = '';
  $('i-pw').required = !saved;
  const mode = LS.get('mode', 'auto');
  for (const r of document.querySelectorAll('input[name=mode]')) r.checked = r.value === mode;
  $('dc-forget').onclick = (e) => {
    e.preventDefault();
    const k = LS.get('keys', {}); delete k[dev.id]; LS.set('keys', k);
    $('d-connect').close(); renderDevices(); openConnect(dev);
  };
  const dlg = $('d-connect');
  dlg.onclose = async () => {
    if (dlg.returnValue !== 'ok') return;
    const mode = document.querySelector('input[name=mode]:checked').value;
    LS.set('mode', mode);
    let key = keys[dev.id] ? unb64(keys[dev.id]) : null;
    if (!key) {
      key = await deriveKey(dev.id, $('i-pw').value);
      // 只保存派生密钥；密码不对会在认证时失败并被删掉
      const k = LS.get('keys', {}); k[dev.id] = b64(key); LS.set('keys', k);
    }
    startSession(dev, key, mode);
  };
  dlg.returnValue = '';
  dlg.showModal();
  if (!saved) $('i-pw').focus();
}

// ---------- 会话 ----------
const STEPS = ['初始化连接', '建立服务器连接', '同步连接信息', '优化连接路径', '设置远程会话', '正在传输数据', '正在传输画面'];

class Session {
  constructor(dev, key, mode) {
    this.dev = dev; this.key = key; this.mode = mode;
    this.sid = ''; this.nonce = ''; this.pc = null; this.input = null; this.move = null;
    this.pendingCands = []; this.step = -1; this.t0 = performance.now(); this.ended = false;
    this.info = null; this.hostKbps = 0; this.lastStats = null; this.pingRTT = null;
    this.timers = [];
  }

  start() {
    show('v-session');
    $('tb-name').textContent = this.dev.name || this.dev.id;
    $('tb-line').textContent = ''; $('tb-stats').textContent = '';
    $('steps').hidden = false; $('st-err').textContent = ''; $('b-st-back').hidden = true;
    $('st-title').textContent = '正在连接 ' + (this.dev.name || this.dev.id);
    const ol = $('st-list'); ol.textContent = '';
    for (const s of STEPS) { const li = document.createElement('li'); li.textContent = s; ol.appendChild(li); }
    this.advance(0);
    this.advance(1); // 已登录服务器
    this.advance(2);
    send({ t: 'connect', id: this.dev.id, mode: this.mode });
    this.timers.push(setTimeout(() => { if (this.step < 6) this.fail('连接超时'); }, 25000));
  }

  advance(i) {
    const lis = $('st-list').children;
    const now = Math.round(performance.now() - this.t0);
    for (let k = 0; k < lis.length; k++) {
      if (k < i && !lis[k].classList.contains('done')) {
        lis[k].className = 'done';
        if (!lis[k].querySelector('small')) { const sm = document.createElement('small'); sm.textContent = now + ' ms'; lis[k].appendChild(sm); }
      }
      if (k === i) lis[k].className = 'active';
    }
    this.step = Math.max(this.step, i);
  }

  fail(msg) {
    if (this.ended) return;
    const lis = $('st-list').children;
    if (this.step >= 0 && lis[this.step]) lis[this.step].className = 'fail';
    if (/密码错误/.test(msg)) { const k = LS.get('keys', {}); delete k[this.dev.id]; LS.set('keys', k); }
    $('steps').hidden = false;
    $('st-title').textContent = '连接失败';
    $('st-err').textContent = msg;
    $('b-st-back').hidden = false;
    this.teardown(false);
  }

  async onSignal(m) {
    switch (m.t) {
      case 'session':
        this.sid = m.sid; this.ice = m.ice || []; this.mode = m.mode || this.mode;
        break;
      case 'challenge':
        this.nonce = m.nonce;
        send({ t: 'auth', sid: this.sid, proof: await sign(this.key, 'auth', this.sid, this.nonce) });
        break;
      case 'offer': {
        const fp = fingerprint(m.sdp);
        const want = await sign(this.key, 'offer', this.sid, this.nonce, fp);
        if (!fp || want !== m.mac) throw new Error('被控端身份校验失败：可能是设备密码不一致，或服务器被篡改');
        this.advance(3);
        await this.setupPC(m.sdp);
        break;
      }
      case 'cand':
        if (this.pc && this.pc.remoteDescription) await this.pc.addIceCandidate(m.cand).catch(() => {});
        else this.pendingCands.push(m.cand);
        break;
      case 'deny':
        this.fail(m.err || '被控端拒绝了连接');
        break;
      case 'bye':
        if (this.pc && this.pc.connectionState === 'connected' && m.err === '对端信令断开') return;
        if (this.step >= 6) this.end('对方结束了会话：' + (m.err || ''));
        else this.fail(m.err || '会话已结束');
        break;
      case 'error':
        this.fail(m.err);
        break;
    }
  }

  async setupPC(offerSDP) {
    const pc = new RTCPeerConnection({
      iceServers: this.mode === 'lan' ? [] : this.ice,
      iceTransportPolicy: this.mode === 'relay' ? 'relay' : 'all',
      bundlePolicy: 'max-bundle',
    });
    this.pc = pc;
    pc.ontrack = (e) => {
      const r = e.receiver;
      // 尽量不攒帧：远控要的是低延迟，不是平滑
      try { r.jitterBufferTarget = 0; } catch {}
      try { r.playoutDelayHint = 0; } catch {}
      const v = $('video');
      v.srcObject = e.streams[0] || new MediaStream([e.track]);
      v.play().catch(() => {});
      const onFrame = () => this.onFirstFrame();
      if (v.requestVideoFrameCallback) v.requestVideoFrameCallback(onFrame);
      else v.addEventListener('playing', onFrame, { once: true });
    };
    pc.ondatachannel = (e) => {
      const ch = e.channel;
      ch.binaryType = 'arraybuffer';
      if (ch.label === 'input') {
        this.input = ch;
        ch.onopen = () => this.advance(6);
        if (ch.readyState === 'open') this.advance(6);
        ch.onmessage = (ev) => { if (typeof ev.data === 'string') this.onCtl(JSON.parse(ev.data)); };
      } else if (ch.label === 'move') {
        this.move = ch;
      }
    };
    pc.onicecandidate = (e) => { if (e.candidate) send({ t: 'cand', sid: this.sid, cand: e.candidate.toJSON() }); };
    pc.onconnectionstatechange = () => {
      const st = pc.connectionState;
      if (st === 'connecting') this.advance(4);
      if (st === 'connected') this.advance(5);
      if (st === 'failed') {
        if (this.step >= 6) this.end('连接中断');
        else this.fail(this.mode === 'lan' ? '局域网内找不到这台电脑' : '网络打不通：检查 VPS 的 3478 / 中转端口是否放行');
      }
    };
    await pc.setRemoteDescription({ type: 'offer', sdp: offerSDP });
    for (const c of this.pendingCands) await pc.addIceCandidate(c).catch(() => {});
    this.pendingCands = [];
    await pc.setLocalDescription(await pc.createAnswer());
    const sdp = pc.localDescription.sdp;
    send({ t: 'answer', sid: this.sid, sdp, mac: await sign(this.key, 'answer', this.sid, this.nonce, fingerprint(sdp)) });
  }

  onFirstFrame() {
    if (this.ended || this.step >= 7) return;
    this.advance(7);
    this.step = 7;
    clearTimeout(this.timers[0]);
    setTimeout(() => { if (!this.ended) $('steps').hidden = true; }, 600);
    Input.attach(this);
    this.timers.push(setInterval(() => this.pollStats(), 1000));
    this.timers.push(setInterval(() => this.ctl({ t: 'ping', ts: performance.now() }), 2000));
    Toolbar.flash();
  }

  onCtl(m) {
    if (m.t === 'info') this.info = m;
    else if (m.t === 'stat') this.hostKbps = m.kbps;
    else if (m.t === 'pong') this.pingRTT = performance.now() - m.ts;
    else if (m.t === 'error') {
      if (this.step < 7) this.fail('被控端：' + m.msg);
      else { $('hud').hidden = false; $('hud').textContent = '被控端错误：' + m.msg; }
    }
  }

  ctl(obj) { if (this.input && this.input.readyState === 'open') this.input.send(JSON.stringify(obj)); }
  sendInput(buf) { if (this.input && this.input.readyState === 'open') this.input.send(buf); }
  sendMove(buf) {
    const ch = this.move && this.move.readyState === 'open' ? this.move : this.input;
    if (ch && ch.readyState === 'open' && ch.bufferedAmount < 16384) ch.send(buf);
  }

  async pollStats() {
    if (!this.pc) return;
    const rep = await this.pc.getStats();
    let inb, pair, local, remote;
    rep.forEach((r) => {
      if (r.type === 'inbound-rtp' && r.kind === 'video') inb = r;
      if (r.type === 'transport' && r.selectedCandidatePairId) pair = rep.get(r.selectedCandidatePairId);
    });
    if (!pair) rep.forEach((r) => { if (r.type === 'candidate-pair' && r.nominated && r.state === 'succeeded') pair = r; });
    if (pair) { local = rep.get(pair.localCandidateId); remote = rep.get(pair.remoteCandidateId); }

    const prev = this.lastStats; const now = performance.now();
    const s = { t: now, bytes: inb?.bytesReceived || 0, frames: inb?.framesDecoded || 0,
      jbd: inb?.jitterBufferDelay || 0, jbn: inb?.jitterBufferEmittedCount || 0,
      dec: inb?.totalDecodeTime || 0, lost: inb?.packetsLost || 0, recv: inb?.packetsReceived || 0 };
    this.lastStats = s;
    if (!prev) return;
    const dt = (now - prev.t) / 1000;
    const mbps = ((s.bytes - prev.bytes) * 8 / dt / 1e6);
    const fps = (s.frames - prev.frames) / dt;
    const jb = s.jbn > prev.jbn ? (s.jbd - prev.jbd) / (s.jbn - prev.jbn) * 1000 : 0;
    const dec = s.frames > prev.frames ? (s.dec - prev.dec) / (s.frames - prev.frames) * 1000 : 0;
    const rtt = pair?.currentRoundTripTime != null ? pair.currentRoundTripTime * 1000 : (this.pingRTT || 0);
    const lossPct = (s.recv - prev.recv + s.lost - prev.lost) > 0 ? (s.lost - prev.lost) / (s.recv - prev.recv + s.lost - prev.lost) * 100 : 0;
    // 端到端估算：单程网络 + 抖动缓冲 + 解码 + 被控端采集编码（NVENC 约 5 ms）
    const e2e = rtt / 2 + jb + dec + 5;

    let line = '直连', cls = 'ok';
    const lt = local?.candidateType, rt = remote?.candidateType;
    // 经 TURN 的本端候选有时被浏览器标成 prflx，但会带 relayProtocol
    if (lt === 'relay' || rt === 'relay' || local?.relayProtocol) { line = 'VPS 中转' + (local?.relayProtocol ? '·' + local.relayProtocol.toUpperCase() : ''); cls = 'warn'; }
    else if (lt === 'host' && rt === 'host') line = '局域网直连';
    else if (lt) line = 'P2P 直连';
    $('tb-line').textContent = line; $('tb-line').className = 'pill ' + cls;
    $('tb-stats').textContent = `${Math.round(rtt)} ms · ${Math.round(fps)} 帧 · ${mbps.toFixed(1)} Mbps`;

    if (!$('hud').hidden) {
      const i = this.info || {};
      $('hud').textContent = [
        `线路      ${line}（本端 ${lt || '-'} / 对端 ${rt || '-'}）`,
        `往返延迟  ${rtt.toFixed(0)} ms` + (this.pingRTT ? `（数据通道 ${this.pingRTT.toFixed(0)} ms）` : ''),
        `端到端    约 ${e2e.toFixed(0)} ms（估算）`,
        `抖动缓冲  ${jb.toFixed(1)} ms   解码 ${dec.toFixed(1)} ms`,
        `画面      ${inb?.frameWidth || '-'}×${inb?.frameHeight || '-'}  ${fps.toFixed(0)} 帧  ${inb?.decoderImplementation || ''}`,
        `码率      收 ${mbps.toFixed(2)} Mbps / 发 ${(this.hostKbps / 1000).toFixed(2)} Mbps  丢包 ${lossPct.toFixed(1)}%`,
        `被控端    ${i.name || ''} ${i.enc || ''} ${i.fps || ''}fps 目标 ${(i.kbps || 0) / 1000} Mbps ${i.source === 'test' ? '测试图案' : ''}${i.inject === false ? ' 不注入键鼠' : ''}`,
      ].join('\n');
    }
  }

  end(reason) {
    if (this.ended) return;
    this.teardown(true);
    if (reason) { $('steps').hidden = false; $('st-title').textContent = '会话结束'; $('st-list').textContent = ''; $('st-err').textContent = reason; $('b-st-back').hidden = false; }
    else backToDevices();
  }

  teardown(sayBye) {
    if (this.ended) return;
    this.ended = true;
    for (const t of this.timers) { clearTimeout(t); clearInterval(t); }
    Input.detach();
    if (sayBye) { this.sendInput(new Uint8Array([7])); this.ctl({ t: 'bye' }); }
    if (this.sid) send({ t: 'bye', sid: this.sid });
    setTimeout(() => { if (this.pc) this.pc.close(); }, 100);
    $('video').srcObject = null;
    if (document.fullscreenElement) document.exitFullscreen().catch(() => {});
  }
}

function startSession(dev, key, mode) {
  if (state.sess && !state.sess.ended) state.sess.teardown(true);
  state.sess = new Session(dev, key, mode);
  state.sess.start();
}

function backToDevices() {
  if (state.sess && !state.sess.ended) state.sess.teardown(true);
  state.sess = null;
  show('v-devices');
  renderDevices();
}

// ---------- 输入 ----------
// KeyboardEvent.code → PC/AT 扫描码（第 1 套），0xE0xx 为扩展键
const SC = {
  Escape: 0x01, Digit1: 0x02, Digit2: 0x03, Digit3: 0x04, Digit4: 0x05, Digit5: 0x06, Digit6: 0x07, Digit7: 0x08,
  Digit8: 0x09, Digit9: 0x0a, Digit0: 0x0b, Minus: 0x0c, Equal: 0x0d, Backspace: 0x0e, Tab: 0x0f,
  KeyQ: 0x10, KeyW: 0x11, KeyE: 0x12, KeyR: 0x13, KeyT: 0x14, KeyY: 0x15, KeyU: 0x16, KeyI: 0x17, KeyO: 0x18, KeyP: 0x19,
  BracketLeft: 0x1a, BracketRight: 0x1b, Enter: 0x1c, ControlLeft: 0x1d,
  KeyA: 0x1e, KeyS: 0x1f, KeyD: 0x20, KeyF: 0x21, KeyG: 0x22, KeyH: 0x23, KeyJ: 0x24, KeyK: 0x25, KeyL: 0x26,
  Semicolon: 0x27, Quote: 0x28, Backquote: 0x29, ShiftLeft: 0x2a, Backslash: 0x2b,
  KeyZ: 0x2c, KeyX: 0x2d, KeyC: 0x2e, KeyV: 0x2f, KeyB: 0x30, KeyN: 0x31, KeyM: 0x32,
  Comma: 0x33, Period: 0x34, Slash: 0x35, ShiftRight: 0x36, NumpadMultiply: 0x37, AltLeft: 0x38, Space: 0x39, CapsLock: 0x3a,
  F1: 0x3b, F2: 0x3c, F3: 0x3d, F4: 0x3e, F5: 0x3f, F6: 0x40, F7: 0x41, F8: 0x42, F9: 0x43, F10: 0x44,
  NumLock: 0xe045, ScrollLock: 0x46, Pause: 0x45,
  Numpad7: 0x47, Numpad8: 0x48, Numpad9: 0x49, NumpadSubtract: 0x4a, Numpad4: 0x4b, Numpad5: 0x4c, Numpad6: 0x4d,
  NumpadAdd: 0x4e, Numpad1: 0x4f, Numpad2: 0x50, Numpad3: 0x51, Numpad0: 0x52, NumpadDecimal: 0x53,
  IntlBackslash: 0x56, F11: 0x57, F12: 0x58, IntlRo: 0x73, IntlYen: 0x7d,
  NumpadEnter: 0xe01c, ControlRight: 0xe01d, NumpadDivide: 0xe035, PrintScreen: 0xe037, AltRight: 0xe038,
  Home: 0xe047, ArrowUp: 0xe048, PageUp: 0xe049, ArrowLeft: 0xe04b, ArrowRight: 0xe04d, End: 0xe04f,
  ArrowDown: 0xe050, PageDown: 0xe051, Insert: 0xe052, Delete: 0xe053, MetaLeft: 0xe05b, MetaRight: 0xe05c, ContextMenu: 0xe05d,
};
const BTN = { 0: 0, 1: 2, 2: 1, 3: 3, 4: 4 }; // 浏览器 button → 协议（0左 1右 2中 3后退 4前进）

function pkt(type, ...fields) {
  // fields: [kind, value]，kind: 'u8' | 'u16' | 'i16'
  let n = 1; for (const [k] of fields) n += k === 'u8' ? 1 : 2;
  const b = new ArrayBuffer(n), dv = new DataView(b);
  dv.setUint8(0, type);
  let o = 1;
  for (const [k, v] of fields) {
    if (k === 'u8') { dv.setUint8(o, v); o += 1; }
    else if (k === 'u16') { dv.setUint16(o, v, true); o += 2; }
    else { dv.setInt16(o, Math.max(-32768, Math.min(32767, v)), true); o += 2; }
  }
  return b;
}

const Input = {
  s: null, wheelAcc: 0, wheelAccX: 0,
  attach(s) {
    this.s = s;
    const v = $('video');
    v.onpointermove = (e) => this.onMove(e);
    v.onpointerdown = (e) => { v.setPointerCapture(e.pointerId); this.onMove(e); this.btn(e, true); };
    v.onpointerup = (e) => this.btn(e, false);
    v.onpointercancel = (e) => this.btn(e, false);
    v.oncontextmenu = (e) => e.preventDefault();
    v.onwheel = (e) => this.onWheel(e);
    window.onkeydown = (e) => this.onKey(e, true);
    window.onkeyup = (e) => this.onKey(e, false);
    window.onblur = () => this.s && this.s.sendInput(new Uint8Array([7]).buffer);
    document.onpointerlockchange = () => {
      const on = document.pointerLockElement === v;
      $('v-session').classList.toggle('locked', on);
      $('b-lock').textContent = on ? '解锁鼠标（Esc）' : '锁定鼠标';
    };
  },
  detach() {
    const v = $('video');
    v.onpointermove = v.onpointerdown = v.onpointerup = v.onpointercancel = v.onwheel = null;
    window.onkeydown = window.onkeyup = window.onblur = null;
    if (document.pointerLockElement) document.exitPointerLock();
    this.s = null;
  },
  // 把页面坐标换成画面内 0..65535，考虑 object-fit: contain 的黑边
  norm(e) {
    const v = $('video'), r = v.getBoundingClientRect();
    const vw = v.videoWidth || 16, vh = v.videoHeight || 9;
    const scale = Math.min(r.width / vw, r.height / vh);
    const w = vw * scale, h = vh * scale;
    const x = (e.clientX - r.left - (r.width - w) / 2) / w;
    const y = (e.clientY - r.top - (r.height - h) / 2) / h;
    return [Math.round(Math.max(0, Math.min(1, x)) * 65535), Math.round(Math.max(0, Math.min(1, y)) * 65535)];
  },
  onMove(e) {
    if (!this.s) return;
    if (document.pointerLockElement) {
      if (e.movementX || e.movementY) this.s.sendInput(pkt(2, ['i16', e.movementX], ['i16', e.movementY]));
      return;
    }
    const [x, y] = this.norm(e);
    this.s.sendMove(pkt(1, ['u16', x], ['u16', y]));
  },
  btn(e, down) {
    if (!this.s) return;
    e.preventDefault();
    const b = BTN[e.button];
    if (b === undefined) return;
    this.s.sendInput(pkt(3, ['u8', b], ['u8', down ? 1 : 0]));
  },
  onWheel(e) {
    if (!this.s) return;
    e.preventDefault();
    const k = e.deltaMode === 1 ? 40 : e.deltaMode === 2 ? 120 * 3 : 1.2; // 像素 → 120/格
    this.wheelAcc += -e.deltaY * k; this.wheelAccX += e.deltaX * k;
    const dy = Math.trunc(this.wheelAcc), dx = Math.trunc(this.wheelAccX);
    if (dy || dx) { this.s.sendInput(pkt(4, ['i16', dy], ['i16', dx])); this.wheelAcc -= dy; this.wheelAccX -= dx; }
  },
  onKey(e, down) {
    if (!this.s || document.activeElement === $('i-text')) return;
    const sc = SC[e.code];
    if (sc === undefined) return;
    e.preventDefault();
    this.s.sendInput(pkt(5, ['u16', sc], ['u8', down ? 1 : 0]));
  },
  text(str) {
    if (!this.s || !str) return;
    const u = enc.encode(str), b = new Uint8Array(u.length + 1);
    b[0] = 6; b.set(u, 1);
    this.s.sendInput(b.buffer);
  },
};

// ---------- 工具栏 ----------
const Toolbar = {
  timer: 0,
  flash() {
    $('toolbar').classList.remove('hide');
    clearTimeout(this.timer);
    this.timer = setTimeout(() => { if (!$('toolbar').matches(':hover')) $('toolbar').classList.add('hide'); }, 3000);
  },
};
document.addEventListener('mousemove', (e) => { if (state.sess && e.clientY < 60) Toolbar.flash(); });
$('b-tb-toggle').onclick = () => Toolbar.flash();
$('b-bye').onclick = () => { if (state.sess) state.sess.end(''); };
$('b-st-back').onclick = backToDevices;
$('b-hud').onclick = () => { $('hud').hidden = !$('hud').hidden; };
$('b-full').onclick = async () => {
  const el = $('v-session');
  if (document.fullscreenElement) { await document.exitFullscreen(); return; }
  try {
    await (el.requestFullscreen ? el.requestFullscreen() : el.webkitRequestFullscreen());
    // Chrome 全屏时可以截获 Esc、Alt+Tab、Win 等系统键
    if (navigator.keyboard && navigator.keyboard.lock) navigator.keyboard.lock().catch(() => {});
  } catch {}
};
$('b-lock').onclick = () => {
  if (document.pointerLockElement) document.exitPointerLock();
  else $('video').requestPointerLock?.();
};
$('b-text').onclick = () => { $('textbar').hidden = !$('textbar').hidden; if (!$('textbar').hidden) $('i-text').focus(); };
$('textbar').onsubmit = (e) => { e.preventDefault(); Input.text($('i-text').value); $('i-text').value = ''; };

// ---------- 启动 ----------
$('f-login').onsubmit = async (e) => {
  e.preventDefault();
  $('login-err').textContent = '';
  const token = $('i-token').value.trim();
  try {
    await login(token);
    state.wantOnline = true;
    if ($('i-remember').checked) LS.set('token', token);
    setServerState(true);
    show('v-devices');
    renderDevices();
  } catch (err) {
    $('login-err').textContent = err.message;
  }
};
$('b-logout').onclick = () => {
  state.wantOnline = false;
  LS.del('token');
  if (state.ws) state.ws.close();
  show('v-login');
};

(async () => {
  if (!window.isSecureContext || !crypto.subtle) {
    $('insecure').hidden = false;
    $('f-login').hidden = true;
    return;
  }
  const saved = LS.get('token', '');
  if (saved) {
    $('i-token').value = saved;
    try { await login(saved); state.wantOnline = true; setServerState(true); show('v-devices'); renderDevices(); return; }
    catch (err) { $('login-err').textContent = err.message; }
  }
  show('v-login');
})();
