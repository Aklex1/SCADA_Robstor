// Voice assistant (default «Искра», name/voice set by the admin). Speech-to-text in the browser
// (Web Speech API, ru-RU); the phrase goes to SCADA, the answer is spoken with the chosen voice.
//  - PC: the microphone is requested when SCADA opens; then SCADA listens all the time and reacts
//    to phrases starting with the assistant's name («Искра, включи свет в переговорной»).
//  - phone / tablet: a sticky button «Голосовая команда» — press and speak.
//  - system admin: a sticky button «Сводка 24 часа» — the last day's serious events read aloud.
import React, { useEffect, useMemo, useRef, useState } from "react";
import { api, getToken } from "../api.js";
import { useStore } from "../store.jsx";

const SR = typeof window !== "undefined" && (window.SpeechRecognition || window.webkitSpeechRecognition);
export const isTouchDevice = () => typeof window !== "undefined" &&
  (window.matchMedia?.("(pointer: coarse)").matches || /Android|iPhone|iPad|Mobile/i.test(navigator.userAgent));

// case forms of the name, as on the server (WakeForms)
export function wakeForms(name) {
  const n = (name || "").toLowerCase().replace(/ё/g, "е").trim();
  if (!n) return [];
  const base = n.slice(0, -1), last = n.slice(-1);
  const extra = last === "а" ? ["ы", "е", "у", "ой", "и"].map((x) => base + x)
    : last === "я" ? ["и", "е", "ю", "ей"].map((x) => base + x)
    : "йь".includes(last) ? ["я", "ю", "е", "ем"].map((x) => base + x)
    : ["а", "у", "е", "ом"].map((x) => n + x);
  return [n, ...extra];
}

const FEMALE = /svetlana|dariya|daria|irina|milena|alena|alyona|katya|ekaterina|anna|elena|maria|natalia|polina|google русский|google russian|female|женск/i;
const MALE = /pavel|dmitr|maxim|yuri|artem|boris|nikolai|filipp|male|мужск/i;

export function ruVoices() {
  try { return (window.speechSynthesis?.getVoices() || []).filter((v) => /^ru/i.test(v.lang)); } catch { return []; }
}

export function pickVoice(cfg) {
  const vs = ruVoices();
  if (cfg?.voice) {
    const exact = vs.find((v) => v.name === cfg.voice);
    if (exact) return exact;
  }
  const want = cfg?.gender === "male" ? MALE : FEMALE;
  const avoid = cfg?.gender === "male" ? FEMALE : MALE;
  // prefer natural/online voices of the wanted gender
  return vs.filter((v) => want.test(v.name)).sort((a, b) => /natural|online/i.test(b.name) - /natural|online/i.test(a.name))[0]
    || vs.find((v) => !avoid.test(v.name)) || vs[0] || null;
}

// Speech output. cfg.tts === "server": natural neural voice synthesized by SCADA (Piper, offline),
// otherwise — or if that fails — the device's own voices. Phrases can be queued («Одну секунду…» then
// the answer); stopSpeaking() cuts everything.
let speakGen = 0;
let speakChain = Promise.resolve();
let cutCurrent = null; // ends the phrase being spoken now
const keepUtter = new Set(); // Chrome drops utterances collected by GC mid-speech (silence) — keep them

function sayBrowser(text, cfg) {
  return new Promise((done) => {
    const ss = window.speechSynthesis;
    if (!ss) return done();
    // Chrome's network voices cut long phrases: speak sentence by sentence
    const parts = text.match(/[^.!?;]+[.!?;]*/g)?.map((x) => x.trim()).filter(Boolean) || [text];
    let i = 0, timer = null;
    const finish = () => { clearInterval(timer); cutCurrent = null; done(); };
    cutCurrent = () => { try { ss.cancel(); } catch {} finish(); };
    const next = () => {
      if (i >= parts.length) return finish();
      const u = new SpeechSynthesisUtterance(parts[i++]);
      u.lang = "ru-RU";
      const v = pickVoice(cfg);
      if (v) u.voice = v;
      u.rate = cfg?.rate || 1;
      u.pitch = cfg?.gender === "male" ? 0.95 : 1.05;
      keepUtter.add(u);
      // Chrome sometimes never fires onend (or blocks speech without a click): don't hang the queue
      let over = false;
      const end = () => { if (over) return; over = true; clearTimeout(safety); keepUtter.delete(u); next(); };
      const safety = setTimeout(end, 2500 + parts[i - 1].length * 110);
      u.onend = u.onerror = end;
      ss.speak(u);
    };
    timer = setInterval(() => { if (ss.paused) ss.resume(); }, 2000); // Chrome stalls after ~15 s otherwise
    next();
  });
}

// Audio for the server voice goes through one AudioContext. Chrome lets a page start sound only after
// a click/key press on it; the context is unlocked by the first such gesture and then plays at once,
// also for answers to spoken commands (no gesture there).
let actx = null;
function audioCtx() {
  if (!actx) { const C = window.AudioContext || window.webkitAudioContext; if (C) actx = new C(); }
  return actx;
}
if (typeof window !== "undefined") {
  const unlock = () => { try { const c = audioCtx(); if (c && c.state !== "running") c.resume(); } catch {} };
  ["pointerdown", "keydown", "touchend"].forEach((ev) => window.addEventListener(ev, unlock, { capture: true, passive: true }));
}

// short «I'm listening» chime: unlike a spoken «Слушаю» it does not cover the start of the command
function chime() {
  try {
    const c = audioCtx();
    if (!c || c.state !== "running") return;
    const t = c.currentTime;
    [[880, 0], [1320, 0.09]].forEach(([f, d]) => {
      const o = c.createOscillator(), g = c.createGain();
      o.frequency.value = f;
      g.gain.setValueAtTime(0.0001, t + d);
      g.gain.exponentialRampToValueAtTime(0.18, t + d + 0.015);
      g.gain.exponentialRampToValueAtTime(0.0001, t + d + 0.12);
      o.connect(g).connect(c.destination);
      o.start(t + d); o.stop(t + d + 0.13);
    });
  } catch {}
}

async function sayServer(text, cfg, gen) {
  const res = await fetch("/api/voice/tts", {
    method: "POST", headers: { "Content-Type": "application/json", Authorization: "Bearer " + getToken() },
    body: JSON.stringify({ text, voice: cfg?.svoice || "" }),
  });
  if (!res.ok) throw new Error("tts " + res.status);
  const data = await res.arrayBuffer();
  if (gen !== speakGen) return; // stopped or replaced while synthesizing
  const c = audioCtx();
  if (c && c.state !== "running") { try { await Promise.race([c.resume(), new Promise((r) => setTimeout(r, 150))]); } catch {} }
  if (c && c.state === "running") {
    const buf = await c.decodeAudioData(data);
    if (gen !== speakGen) return;
    await new Promise((done) => {
      const src = c.createBufferSource();
      src.buffer = buf;
      src.connect(c.destination);
      const safety = setTimeout(() => finish(), buf.duration * 1000 + 1500);
      const finish = () => { clearTimeout(safety); cutCurrent = null; done(); };
      cutCurrent = () => { try { src.stop(); } catch {} finish(); };
      src.onended = finish;
      src.start();
    });
    return;
  }
  // no unlocked context yet: try a plain <audio> (works if the page already had a click)
  const url = URL.createObjectURL(new Blob([data], { type: "audio/wav" }));
  try {
    await new Promise((done, fail) => {
      const au = new Audio(url);
      const finish = () => { cutCurrent = null; done(); };
      cutCurrent = () => { au.pause(); finish(); };
      au.onended = finish;
      au.onerror = () => { cutCurrent = null; fail(new Error("audio")); };
      au.play().catch((e) => { cutCurrent = null; fail(e); });
    });
  } finally { URL.revokeObjectURL(url); }
}

let speakingNow = 0;
export const isSpeaking = () => speakingNow > 0 || !!window.speechSynthesis?.speaking;

export function speak(text, cfg, { queue = false } = {}) {
  if (!text) return Promise.resolve();
  if (!queue) stopSpeaking();
  const gen = speakGen;
  const clean = text.replace(/[«»]/g, "").replace(/°/g, " градусов");
  speakChain = speakChain.then(async () => {
    if (gen !== speakGen) return;
    speakingNow++;
    try {
      if (cfg?.tts === "server") {
        try { await sayServer(clean, cfg, gen); return; } catch (e) { console.warn("voice: server audio failed, using browser voice", e); if (gen !== speakGen) return; }
      }
      await sayBrowser(clean, cfg);
    } finally { speakingNow--; }
  }).catch(() => {});
  return speakChain;
}

const YESNO_RE = /^\s*(да|нет|подтверждаю|не надо)[\s.!]*$/i;

// «Искра, стоп» — stop talking (handled in the browser, nothing goes to the server)
const STOP_RE = /^\s*(стоп|хватит|замолчи|молчи|тише|перестань|отмена|достаточно|прекрати)[\s.!]*$/i;

export function stopSpeaking() { speakGen++; try { cutCurrent?.(); } catch {} try { window.speechSynthesis?.cancel(); } catch {} }

const IconMic = ({ size = 22 }) => (
  <svg viewBox="0 0 24 24" width={size} height={size} aria-hidden><path fill="currentColor" d="M12 15a3 3 0 0 0 3-3V6a3 3 0 0 0-6 0v6a3 3 0 0 0 3 3Zm5-3a5 5 0 0 1-10 0H5a7 7 0 0 0 6 6.92V21h2v-2.08A7 7 0 0 0 19 12h-2Z" /></svg>
);
const IconReport = () => (
  <svg viewBox="0 0 24 24" width="20" height="20" aria-hidden fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
    <path d="M9 4h6a1 1 0 0 1 1 1v1H8V5a1 1 0 0 1 1-1Z" /><path d="M16 5h2a1 1 0 0 1 1 1v14a1 1 0 0 1-1 1H6a1 1 0 0 1-1-1V6a1 1 0 0 1 1-1h2" />
    <path d="M9 12h6M9 16h4" /><circle cx="17.5" cy="17.5" r="0" />
  </svg>
);
const IconStop = () => <svg viewBox="0 0 24 24" width="18" height="18" aria-hidden><rect x="6" y="6" width="12" height="12" rx="2.5" fill="currentColor" /></svg>;
const Eq = () => <span className="veq" aria-hidden>{[0, 1, 2, 3].map((i) => <i key={i} style={{ animationDelay: `${i * 0.13}s` }} />)}</span>;

function getPref(k, d) { try { const v = localStorage.getItem(k); return v == null ? d : v === "1"; } catch { return d; } }
function setPref(k, v) { try { localStorage.setItem(k, v ? "1" : "0"); } catch {} }

export default function VoiceAssistant() {
  const { voice } = useStore();
  const touch = useMemo(isTouchDevice, []);
  const secure = window.isSecureContext;
  const allowed = !!voice?.allowed && !!SR;
  const name = voice?.name || "Искра";
  const forms = useMemo(() => wakeForms(name), [name]);
  const wakeRe = useMemo(() => new RegExp(`^\\s*(${forms.join("|")})[\\s,.!]*`, "i"), [forms]);
  const wakeAnyRe = useMemo(() => new RegExp(`(^|\\s)(${forms.join("|")})([\\s,.!]+|$)`, "i"), [forms]);

  const [panel, setPanel] = useState(false);
  const [listening, setListening] = useState(false);
  const [heard, setHeard] = useState("");
  const [answer, setAnswer] = useState(null);
  const [always, setAlways] = useState(() => getPref("scada.voice.always", true)); // PC: listen by the name
  const [micOK, setMicOK] = useState(null); // null = not asked, true/false
  // «Искра» heard: animated indicator; for 8 s the next phrase is a command even without the name
  const [awake, setAwake] = useState(false);
  const awakeUntil = useRef(0);
  const awakeTimer = useRef(null);
  const wake = (ms = 8000) => {
    awakeUntil.current = Date.now() + ms;
    setAwake(true);
    clearTimeout(awakeTimer.current);
    awakeTimer.current = setTimeout(() => { awakeUntil.current = 0; setAwake(false); }, ms);
  };
  const sleep = (delay = 1500) => {
    awakeUntil.current = 0;
    clearTimeout(awakeTimer.current);
    awakeTimer.current = setTimeout(() => setAwake(false), delay);
  };
  const rec = useRef(null);
  const alwaysRef = useRef(always);
  alwaysRef.current = always && !touch;
  const consumeRef = useRef(null);
  const confirmRef = useRef(false); // a «…? Подтверждаете?» question is waiting for the answer
  const micOKRef = useRef(micOK);
  micOKRef.current = micOK;
  const cfgRef = useRef(voice);
  cfgRef.current = voice;

  // voices load asynchronously in Chrome
  useEffect(() => { try { window.speechSynthesis?.getVoices(); window.speechSynthesis && (window.speechSynthesis.onvoiceschanged = () => {}); } catch {} }, []);

  const [speaking, setSpeaking] = useState(false);
  useEffect(() => { // show «Стоп» while the assistant talks
    const t = setInterval(() => setSpeaking(isSpeaking()), 300);
    return () => clearInterval(t);
  }, []);

  // questions that need fresh data: say «Одну секунду, сверяю данные» right away and show it
  const QUERY_RE = /температур|градус|сколько|что включено|что работает|что горит|сводк/i;
  const [thinking, setThinking] = useState(false);
  const friendly = (e) => (e?.status ? e.message : "Нет связи с сервером SCADA. Повторите, пожалуйста, через пару секунд.");

  const send = async (text) => {
    const t = text.trim();
    if (!t) return;
    setHeard(t);
    if (STOP_RE.test(t)) { stopSpeaking(); setAnswer({ ok: true, say: "Остановлено" }); return; }
    confirmRef.current = false;
    const query = QUERY_RE.test(t);
    setThinking(true);
    setAnswer({ ok: true, say: "Одну секунду, сверяю данные…", wait: true });
    if (query) speak("Одну секунду, сверяю данные", cfgRef.current);
    try {
      const r = await api("/api/voice/command", { method: "POST", body: { text: t } });
      setAnswer(r);
      const spoken = speak(r.say, cfgRef.current, { queue: query });
      // «…? Скажите да или нет»: once the question is spoken, start recognition afresh — Chrome would
      // otherwise glue the answer to the assistant's own words heard from the speakers (and drop it)
      // after every answer recognition starts afresh: pieces heard while she talked must not stick to the next command
      confirmRef.current = !!r.confirm;
      spoken.then(() => { consumeRef.current?.(); if (r.confirm) wake(12000); }); // drop what was heard while she talked
      return r;
    } catch (e) {
      const msg = friendly(e);
      setAnswer({ ok: false, say: msg });
      speak(msg, cfgRef.current, { queue: query });
    } finally { setThinking(false); }
  };

  const listen = (continuous) => {
    if (!SR || !secure) return;
    try { rec.current?.abort(); } catch {}
    const r = new SR();
    r.lang = "ru-RU";
    r.interimResults = true;
    r.continuous = continuous;
    // Chrome gives one phrase as several result pieces at once («Искра освещение разработчики» + «включи»)
    // and marks it final only ~1–1.5 s after you stop. So: the pieces from `base` on are joined into one
    // phrase; a phrase that has not changed for QUIET ms is taken at once; taken pieces are consumed.
    // A phrase without an action («освещение разработчики» … pause) is kept until «…включи» comes.
    const QUIET = 700;
    const VERB_RE = /(включ|выключ|отключ|зажг|погас|потуш|запуст|откр|закр|подним|опуст|останов|стоп|постав|установ|выстав|сдела|измен|какая|какой|сколько|что|отмен|верни|^\s*да|^\s*нет|помощ|помоги|умееш|можешь|команд|подтвержд|выполня|давай|конечно|не надо|отстав|пошут|шут|анекдот|развесел|рассмеш|температур|градус)/i;
    // base: the first result piece not yet taken; skip: words of that piece already taken (Chrome keeps
    // extending an unfinished piece — «…скажите да или нет» heard from the speakers, then your «да»)
    let base = 0, len = 0, skip = 0, quietTimer = null, sentText = "", results = null;
    // the name anywhere in the phrase; the command is what follows it
    const splitWake = (text) => {
      // the last «Искра» wins: an unfinished phrase before it is dropped
      let m, last = null;
      const re = new RegExp(wakeAnyRe.source, "gi");
      while ((m = re.exec(text))) { last = m; if (m[0] === "") re.lastIndex++; }
      return last ? { named: true, cmd: text.slice(last.index + last[0].length).trim() } : { named: false, cmd: text.trim() };
    };
    const unfinished = (t) => {
      const w = t.toLowerCase().split(/\s+/).pop() || "";
      return ["в", "во", "на", "у", "к", "по", "с", "со", "и", "все", "всё", "весь", "всю", "свет", "лампы", "лампу", "раздел", "локацию", "локации"].includes(w)
        || /^(освещ|просвещ|штор|жалюз|портьер)/.test(w)
        || (/^(включ|выключ|отключ|зажг|погас|откр|закр|постав|установ)/.test(w) && t.trim().split(/\s+/).length === 1); // the verb alone
    };
    const consume = () => {
      clearTimeout(quietTimer);
      const last = results && len > 0 ? results[len - 1] : null;
      if (last && !last.isFinal) { // keep listening to the rest of this piece
        if (base === len - 1) skip += last[0].transcript.trim().split(/\s+/).length - skip;
        else skip = last[0].transcript.trim().split(/\s+/).length;
        base = len - 1;
      } else { base = len; skip = 0; }
    };
    consumeRef.current = consume;
    // «…? Скажите да или нет»: listen for the answer without the name
    const after = (rep) => (rep?.confirm ? wake(15000) : sleep());
    const act = (text) => {
      clearTimeout(quietTimer);
      if (!continuous) { consume(); send(text).then(after, () => sleep()); return; }
      const { named, cmd } = splitWake(text);
      const followUp = !named && Date.now() < awakeUntil.current;
      if (!named && !followUp) { consume(); return; }
      if (STOP_RE.test(cmd)) { consume(); stopSpeaking(); setAnswer({ ok: true, say: "Остановлено" }); sleep(600); return; }
      if (isSpeaking()) { consume(); return; } // the assistant hears itself — only «стоп» counts while it talks
      setPanel(true);
      if (!cmd) { setAnswer({ ok: true, say: "Слушаю…" }); chime(); wake(); consume(); return; }
      if (!VERB_RE.test(cmd) && cmd.split(/\s+/).length < 8) { setHeard(cmd + " …"); wake(); return; } // wait for «включи»
      if (cmd === sentText) { consume(); return; } // the final copy of a phrase already taken
      consume();
      sentText = cmd;
      send(cmd).then(after, () => sleep());
    };
    r.onresult = (e) => {
      len = e.results.length;
      const parts = [];
      let final = true;
      results = e.results;
      for (let i = base; i < len; i++) {
        let t = e.results[i][0].transcript;
        if (i === base && skip) t = t.trim().split(/\s+/).slice(skip).join(" ");
        parts.push(t);
        if (!e.results[i].isFinal) final = false;
      }
      const text = parts.join(" ").replace(/\s+/g, " ").trim();
      console.debug("voice heard", base, len, final ? "final" : "interim", JSON.stringify(text), isSpeaking() ? "(while speaking)" : "");
      if (!text) return;
      const { named, cmd } = splitWake(text);
      const followUp = continuous && !named && Date.now() < awakeUntil.current; // command right after «Искра»
      if (continuous && !named && !followUp) { if (final) consume(); return; }
      // a short answer to «…? Подтверждаете?» is taken even while she talks (her question has no «да»/«нет» in it)
      const answerOver = continuous && confirmRef.current && isSpeaking() && YESNO_RE.test(cmd);
      if (answerOver) { stopSpeaking(); confirmRef.current = false; clearTimeout(quietTimer); consume(); send(cmd).then(after, () => sleep()); return; }
      if (continuous && isSpeaking() && !(named && STOP_RE.test(cmd))) { consume(); return; } // own voice (and anything said over it)
      setHeard(named ? cmd : text);
      if (continuous && named) wake(); // the name heard (even mid-phrase): show the indicator at once
      clearTimeout(quietTimer);
      if (final) {
        if (continuous && unfinished(cmd)) { quietTimer = setTimeout(() => act(text), 1200); return; } // «включи освещение» + «разработчики» next
        act(text); return;
      }
      if (continuous && named && !cmd) return; // the name alone: the command may follow after a pause
      // the phrase stops on «освещение», «свет», «все», «в»…: more is coming («…разработчики») — wait for the final
      if (unfinished(cmd)) return;
      quietTimer = setTimeout(() => act(text), QUIET);
    };
    r.onend = () => {
      if (rec.current !== r) return; // replaced by a fresh session
      setListening(false);
      if (!continuous) { rec.current = null; sleep(600); return; } // phone: one phrase per press
      if (continuous && alwaysRef.current) setTimeout(() => { if (rec.current === r) listen(true); }, 300);
    };
    r.onerror = (e) => {
      if (e.error === "not-allowed" || e.error === "service-not-allowed") { setMicOK(false); setAlways(false); }
    };
    rec.current = r;
    setListening(true);
    try { r.start(); } catch { setListening(false); }
    // phone: Chrome sometimes never ends a session — give up after 12 s
    if (!continuous) setTimeout(() => { if (rec.current === r) stopListen(); }, 12000);
  };

  // the second press on «Голосовая команда»: stop listening (what was said is still sent)
  const stopListen = () => {
    const r = rec.current;
    try { r?.stop(); } catch {}
    setTimeout(() => { // stop() did not end it: cut
      if (rec.current === r) { try { r?.abort(); } catch {} rec.current = null; setListening(false); sleep(300); }
    }, 1500);
  };

  // PC: ask for the microphone right away, then listen for the name
  useEffect(() => {
    if (!allowed || !secure || touch) return;
    let stop = false;
    navigator.mediaDevices?.getUserMedia({ audio: true }).then((s) => {
      s.getTracks().forEach((t) => t.stop());
      if (stop) return;
      setMicOK(true);
      if (alwaysRef.current) listen(true);
    }).catch(() => setMicOK(false));
    return () => { stop = true; try { rec.current?.abort(); } catch {} };
  }, [allowed, secure, touch]);
  useEffect(() => {
    if (!allowed || touch || !micOK) return;
    if (always) listen(true); else { try { rec.current?.abort(); } catch {} }
  }, [always]);

  const summary = async () => {
    setPanel(true);
    setHeard("Сводка за 24 часа");
    setAnswer({ ok: true, say: "Одну секунду, собираю сводку…", wait: true });
    setThinking(true);
    speak("Одну секунду, собираю сводку", cfgRef.current);
    try {
      const r = await api("/api/voice/summary");
      setAnswer({ ok: true, say: r.say, lines: r.lines });
      speak(r.say, cfgRef.current, { queue: true });
    } catch (e) { const m = friendly(e); setAnswer({ ok: false, say: m }); speak(m, cfgRef.current, { queue: true }); }
    finally { setThinking(false); }
  };

  const showSummary = !!voice?.summary;
  if (!allowed && !showSummary) return null;
  const httpsURL = `https://${location.hostname}:8443/${location.hash}`;

  return (
    <>
      {(awake || thinking) && (
        <div className="voice-wake" role="status" aria-live="polite">
          <div className="voice-wake-orb">
            <span className="ring r1" /><span className="ring r2" /><span className="ring r3" />
            <svg viewBox="0 0 24 24" width="38" height="38" aria-hidden><path fill="currentColor" d="M12 15a3 3 0 0 0 3-3V6a3 3 0 0 0-6 0v6a3 3 0 0 0 3 3Zm5-3a5 5 0 0 1-10 0H5a7 7 0 0 0 6 6.92V21h2v-2.08A7 7 0 0 0 19 12h-2Z" /></svg>
          </div>
          <div className="voice-wake-bars">{[0, 1, 2, 3, 4].map((i) => <span key={i} style={{ animationDelay: `${i * 0.12}s` }} />)}</div>
          <div className="voice-wake-text"><b>{name}</b> {thinking ? "сверяет данные…" : "слушает…"}</div>
          {heard && <div className="voice-wake-heard">«{heard.replace(wakeRe, "")}»</div>}
        </div>
      )}
      <div className={"vdock" + (touch ? " touch" : "")}>
        {showSummary && (speaking ? (
          <button className="vbtn tonal stop" onClick={stopSpeaking} title={`или скажите «${name}, стоп»`}>
            <IconStop /><span>Стоп</span>
          </button>
        ) : (
          <button className="vbtn tonal" onClick={summary} title="Озвучить серьёзные события за последние 24 часа">
            <IconReport /><span>{touch ? "Сводка" : "Сводка 24 ч"}</span>
          </button>
        ))}
        {allowed && (touch ? (
          <button className={"vbtn primary" + (listening ? " live" : "")}
            onClick={() => { setPanel(true); if (!secure) return; if (listening) stopListen(); else { wake(10000); listen(false); } }}>
            {listening ? <Eq /> : <IconMic />}<span>{listening ? "Говорите… · Стоп" : "Голосовая команда"}</span>
          </button>
        ) : (
          <button className={"vfab" + (listening ? " live" : "")} onClick={() => setPanel((p) => !p)} aria-label={`Голосовой помощник «${name}»`}
            title={listening ? `Слушаю — скажите «${name}, …»` : `Голосовой помощник «${name}»`}>
            <span className="vfab-ring" /><IconMic size={26} />
          </button>
        ))}
      </div>
      {panel && (
        <div className={"voice-panel" + (touch ? " touch" : "")} role="dialog" aria-label={name}>
          <div className="row" style={{ justifyContent: "space-between" }}>
            <b>{name} {listening && <span className="voice-dot" title="микрофон включён" />}</b>
            <span className="row" style={{ gap: 6 }}>
              {speaking && <button className="danger" onClick={stopSpeaking} title={`или скажите «${name}, стоп»`}>■ Стоп</button>}
              <button className="ghost" onClick={() => { stopSpeaking(); setPanel(false); }}>✕</button>
            </span>
          </div>
          {allowed && !secure && (
            <div className="hint" style={{ marginTop: 0 }}>
              Микрофон работает только по защищённому адресу: <a href={httpsURL}>{httpsURL}</a> (браузер один раз предупредит о сертификате —
              «Дополнительно» → «Перейти на сайт»). На самом ПК SCADA можно открыть <b>http://localhost:8090</b>.
            </div>
          )}
          {allowed && secure && micOK === false && <div className="err">Нет доступа к микрофону: разрешите его в настройках сайта (значок замка в адресной строке).</div>}
          {allowed && secure && !touch && micOK && (
            <div className="muted" style={{ fontSize: 12 }}>
              {always ? <>Слушаю всё время — начинайте команду со слова «<b>{name}</b>», например: «{name}, включи свет в переговорной».</> : "Постоянное прослушивание выключено."}
            </div>
          )}
          <div className="voice-heard">{heard ? `«${heard}»` : touch ? "Нажмите «Голосовая команда» и скажите" : ""}</div>
          {answer && (
            <div className={"voice-answer " + (answer.wait ? "wait" : answer.ok ? "ok" : "bad")}>
              {answer.confirm && (
                <span className="row" style={{ gap: 8, float: "right" }}>
                  <button className="primary" onClick={() => send("да")}>Да</button>
                  <button onClick={() => send("нет")}>Нет</button>
                </span>
              )}
              {answer.wait ? <span className="row" style={{ gap: 10 }}><span className="vthink" aria-hidden><i /><i /><i /></span>{answer.say}</span> : answer.lines?.length ? <ul style={{ margin: 0, paddingLeft: 18 }}>{answer.lines.map((l, i) => <li key={i}>{l}</li>)}</ul> : answer.say}
              {answer.options?.length > 0 && (
                <div className="voice-options">
                  {answer.options.map((o) => <button key={o.text} onClick={() => send(o.text)}>{o.label}</button>)}
                </div>
              )}
            </div>
          )}
          {allowed && (
            <div className="row" style={{ gap: 8, flexWrap: "wrap" }}>
              {!touch && secure && micOK && (
                <label className="row" style={{ gap: 6, fontSize: 12 }}>
                  <input type="checkbox" className="toggle" checked={always} onChange={(e) => { setAlways(e.target.checked); setPref("scada.voice.always", e.target.checked); }} />
                  слушать постоянно (по имени «{name}»)
                </label>
              )}
              {!touch && secure && micOK && !always && <button className="primary" disabled={listening} onClick={() => listen(false)}>{listening ? "Слушаю…" : "Сказать команду"}</button>}
            </div>
          )}
          {allowed && (
            <form className="row" style={{ gap: 6 }} onSubmit={(e) => { e.preventDefault(); const t = e.target.elements.q.value; e.target.reset(); send(t); }}>
              <input name="q" placeholder="или напишите команду" style={{ flex: 1 }} />
              <button>→</button>
            </form>
          )}
        </div>
      )}
    </>
  );
}
