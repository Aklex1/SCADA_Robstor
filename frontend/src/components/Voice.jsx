// Voice assistant «Робин»: microphone button (speech-to-text in the browser, Web Speech API, ru-RU),
// the phrase goes to SCADA (/api/voice/command), the answer is spoken back (speechSynthesis).
// Two ways: press the button and speak; or «слушать постоянно» — commands start with «Робин».
import React, { useEffect, useRef, useState } from "react";
import { api } from "../api.js";
import { useStore } from "../store.jsx";

const SR = typeof window !== "undefined" && (window.SpeechRecognition || window.webkitSpeechRecognition);
const WAKE = /^(робин|робина|робину)[\s,.!]*/i;

function speak(text) {
  try {
    if (!window.speechSynthesis || !text) return;
    window.speechSynthesis.cancel();
    const u = new SpeechSynthesisUtterance(text.replace(/«|»/g, ""));
    u.lang = "ru-RU";
    const ru = window.speechSynthesis.getVoices().find((v) => v.lang?.startsWith("ru"));
    if (ru) u.voice = ru;
    window.speechSynthesis.speak(u);
  } catch {}
}

function getPref(k, d) { try { const v = localStorage.getItem(k); return v == null ? d : v === "1"; } catch { return d; } }
function setPref(k, v) { try { localStorage.setItem(k, v ? "1" : "0"); } catch {} }

export default function VoiceButton() {
  const { voice } = useStore();
  const [listening, setListening] = useState(false);
  const [heard, setHeard] = useState("");
  const [answer, setAnswer] = useState(null); // {ok, say}
  const [open, setOpen] = useState(false);
  const [always, setAlways] = useState(() => getPref("scada.voice.always", false));
  const [talk, setTalk] = useState(() => getPref("scada.voice.speak", true));
  const rec = useRef(null);
  const alwaysRef = useRef(always);
  alwaysRef.current = always;

  const allowed = voice?.allowed;
  const secure = window.isSecureContext;

  const send = async (text) => {
    const t = text.trim();
    if (!t) return;
    setHeard(t);
    try {
      const r = await api("/api/voice/command", { method: "POST", body: { text: t } });
      setAnswer(r);
      if (talk) speak(r.say);
    } catch (e) {
      setAnswer({ ok: false, say: e.message });
      if (talk) speak(e.message);
    }
  };

  const start = (continuous) => {
    if (!SR || !secure) return;
    try { rec.current?.abort(); } catch {}
    const r = new SR();
    r.lang = "ru-RU";
    r.interimResults = true;
    r.continuous = continuous;
    r.maxAlternatives = 1;
    r.onresult = (e) => {
      const res = e.results[e.results.length - 1];
      const text = res[0].transcript;
      setHeard(text);
      if (!res.isFinal) return;
      if (continuous) {
        if (WAKE.test(text.trim())) send(text.trim().replace(WAKE, ""));
      } else {
        send(text);
      }
    };
    r.onend = () => {
      setListening(false);
      if (continuous && alwaysRef.current) setTimeout(() => start(true), 400); // keep listening
    };
    r.onerror = (e) => { if (e.error === "not-allowed") { setAnswer({ ok: false, say: "Браузер запретил доступ к микрофону." }); setAlways(false); } };
    rec.current = r;
    setListening(true);
    try { r.start(); } catch {}
  };

  useEffect(() => {
    if (!allowed) return;
    if (always) start(true);
    else { try { rec.current?.abort(); } catch {} }
    return () => { try { rec.current?.abort(); } catch {} };
  }, [always, allowed]);

  if (!allowed) return null;

  const httpsURL = `https://${location.hostname}:8443${location.pathname}${location.hash}`;
  return (
    <>
      <button className={"voice-fab" + (listening ? " on" : "")} title="Голосовой помощник «Робин»"
        onClick={() => { setOpen(true); if (secure && SR && !always) start(false); }}>
        <svg viewBox="0 0 24 24" width="26" height="26" aria-hidden><path fill="currentColor" d="M12 15a3 3 0 0 0 3-3V6a3 3 0 0 0-6 0v6a3 3 0 0 0 3 3Zm5-3a5 5 0 0 1-10 0H5a7 7 0 0 0 6 6.92V21h2v-2.08A7 7 0 0 0 19 12h-2Z" /></svg>
      </button>
      {open && (
        <div className="voice-panel" role="dialog" aria-label="Робин">
          <div className="row" style={{ justifyContent: "space-between" }}>
            <b>Робин {listening && <span className="voice-dot" />}</b>
            <button className="ghost" onClick={() => { setOpen(false); if (!always) { try { rec.current?.abort(); } catch {} } }}>✕</button>
          </div>
          {!secure ? (
            <div className="hint" style={{ marginTop: 0 }}>
              Микрофон работает только по защищённому адресу. Откройте <a href={httpsURL}>{httpsURL}</a> — браузер предупредит о сертификате:
              «Дополнительно» → «Перейти на сайт». Войти нужно будет заново.
            </div>
          ) : !SR ? (
            <div className="hint" style={{ marginTop: 0 }}>Этот браузер не умеет распознавать речь. Используйте Chrome, Edge или Яндекс.Браузер; на телефоне — Chrome.</div>
          ) : (
            <>
              <div className="voice-heard">{heard ? `«${heard}»` : listening ? "Слушаю… скажите команду" : "Нажмите на микрофон и скажите команду"}</div>
              {answer && <div className={"voice-answer " + (answer.ok ? "ok" : "bad")}>{answer.say}</div>}
              <div className="row" style={{ gap: 8, flexWrap: "wrap" }}>
                {!always && <button className="primary" disabled={listening} onClick={() => start(false)}>{listening ? "Слушаю…" : "Говорить"}</button>}
                <label className="row" style={{ gap: 6, fontSize: 12 }}>
                  <input type="checkbox" className="toggle" checked={always} onChange={(e) => { setAlways(e.target.checked); setPref("scada.voice.always", e.target.checked); }} />
                  слушать постоянно (команды начинать со слова «Робин»)
                </label>
                <label className="row" style={{ gap: 6, fontSize: 12 }}>
                  <input type="checkbox" className="toggle" checked={talk} onChange={(e) => { setTalk(e.target.checked); setPref("scada.voice.speak", e.target.checked); }} />
                  отвечать голосом
                </label>
              </div>
              <form className="row" style={{ gap: 6 }} onSubmit={(e) => { e.preventDefault(); const t = e.target.elements.q.value; e.target.reset(); send(t); }}>
                <input name="q" placeholder="или напишите команду" style={{ flex: 1 }} />
                <button>→</button>
              </form>
            </>
          )}
        </div>
      )}
    </>
  );
}
