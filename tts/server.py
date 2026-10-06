"""ROBSTOR SCADA speech service: Piper + Vosk TTS behind a tiny HTTP API.

GET  /voices                      -> [{"id","name","gender","engine"}]   (only voices ready to speak)
POST /synth {voice, rate, text}   -> audio/wav   (503 while a model is still loading)
GET  /health                      -> {"piper": [...], "vosk": "ready|loading|error: ..."}
"""
import io
import json
import logging
import os
import tempfile
import threading
import urllib.request
import wave
import zipfile
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

from ru_numbers import numbers_to_words

MODELS = os.environ.get("MODELS", "/models")
PORT = int(os.environ.get("PORT", "5002"))
HF = "https://huggingface.co/rhasspy/piper-voices/resolve/main/ru/ru_RU/{v}/medium/ru_RU-{v}-medium.onnx{ext}"
PIPER = {"irina": ("Ирина", "female"), "denis": ("Денис", "male"), "dmitri": ("Дмитрий", "male")}
VOSK_NAME = "vosk-model-tts-ru-0.9-multi"
VOSK_URL = "https://alphacephei.com/vosk/models/" + VOSK_NAME + ".zip"
VOSK = [("vosk0", "Vosk: женский 1", "female", 0), ("vosk1", "Vosk: женский 2", "female", 1),
        ("vosk2", "Vosk: женский 3", "female", 2), ("vosk3", "Vosk: мужской 1", "male", 3),
        ("vosk4", "Vosk: мужской 2", "male", 4)]

log = logging.getLogger("tts")


class UnknownVoice(Exception):
    pass
state = {"piper": {}, "vosk": None, "vosk_status": "loading", "piper_status": "loading", "errors": []}
lock = threading.Lock()  # one synthesis at a time per engine is enough for an assistant


def fetch(url, dst):
    if os.path.exists(dst):
        return
    state["vosk_status" if "vosk" in url else "piper_status"] = "downloading"
    tmp = dst + ".part"
    log.info("download %s", url)
    req = urllib.request.Request(url, headers={"User-Agent": "Mozilla/5.0 ROBSTOR-SCADA"})
    with urllib.request.urlopen(req, timeout=60) as r, open(tmp, "wb") as f:
        while True:
            b = r.read(1 << 20)
            if not b:
                break
            f.write(b)
    os.replace(tmp, dst)


def prepare_piper():
    try:
        from piper import PiperVoice
    except Exception as e:  # Vosk still works
        log.error("piper is not available: %s", e)
        state["piper_status"] = "error: " + str(e)
        state["errors"].append("piper: " + str(e))
        return
    d = os.path.join(MODELS, "piper")
    os.makedirs(d, exist_ok=True)
    for vid in PIPER:
        try:
            m = os.path.join(d, f"ru_RU-{vid}-medium.onnx")
            fetch(HF.format(v=vid, ext=""), m)
            fetch(HF.format(v=vid, ext=".json"), m + ".json")
            state["piper"][vid] = PiperVoice.load(m)
            log.info("piper %s ready", vid)
        except Exception as e:  # keep the others
            log.error("piper %s: %s", vid, e)
            state["errors"].append("piper %s: %s" % (vid, e))
    state["piper_status"] = "ready" if state["piper"] else "error"


def prepare_vosk():
    try:
        from vosk_tts import Model, Synth
        d = os.path.join(MODELS, VOSK_NAME)
        if not os.path.exists(os.path.join(d, "model.onnx")):
            z = os.path.join(MODELS, VOSK_NAME + ".zip")
            fetch(VOSK_URL, z)
            with zipfile.ZipFile(z) as f:
                f.extractall(MODELS)
            os.remove(z)
        log.info("vosk: loading the model (about 2 minutes)")
        state["vosk"] = Synth(Model(model_path=d))
        state["vosk_status"] = "ready"
        log.info("vosk ready")
    except Exception as e:
        state["vosk_status"] = "error: " + str(e)
        state["errors"].append("vosk: " + str(e))
        log.error("vosk: %s", e)


def voices():
    out = []
    if state["vosk"] is not None:
        out += [{"id": i, "name": n, "gender": g, "engine": "vosk"} for i, n, g, _ in VOSK]
    out += [{"id": k, "name": PIPER[k][0], "gender": PIPER[k][1], "engine": "piper"} for k in PIPER if k in state["piper"]]
    return out


def synth(voice, rate, text):
    rate = min(1.3, max(0.7, float(rate or 1)))
    buf = io.BytesIO()
    if voice in state["piper"]:
        with lock, wave.open(buf, "wb") as w:
            state["piper"][voice].synthesize(text, w, length_scale=1 / rate, sentence_silence=0.15)
        return buf.getvalue()
    sp = {i: s for i, _, _, s in VOSK}.get(voice)
    if sp is None:
        raise UnknownVoice("голос %s не установлен" % voice)
    if state["vosk"] is None:
        raise RuntimeError("голос Vosk загружается (около 2 минут после запуска)")
    path = os.path.join(tempfile.gettempdir(), "vosk_%d.wav" % threading.get_ident())
    # the Russian model knows Cyrillic words only: Latin words (RT6, Lounge…) are dropped instead of failing
    import re
    text = numbers_to_words(text)  # and no digits
    text = re.sub(r"[A-Za-z]+", " ", text).strip() or "."
    with lock:
        state["vosk"].synth(text, path, speaker_id=sp, speech_rate=rate)
    with open(path, "rb") as f:
        return f.read()


class H(BaseHTTPRequestHandler):
    def _json(self, code, obj):
        b = json.dumps(obj, ensure_ascii=False).encode()
        self.send_response(code)
        self.send_header("Content-Type", "application/json; charset=utf-8")
        self.send_header("Content-Length", str(len(b)))
        self.end_headers()
        self.wfile.write(b)

    def do_GET(self):
        if self.path.startswith("/voices"):
            return self._json(200, voices())
        if self.path.startswith("/health"):
            return self._json(200, {"piper": list(state["piper"]), "piper_status": state["piper_status"],
                                    "vosk": state["vosk_status"], "errors": state["errors"][-5:]})
        self._json(404, {"error": "not found"})

    def do_POST(self):
        if not self.path.startswith("/synth"):
            return self._json(404, {"error": "not found"})
        try:
            n = int(self.headers.get("Content-Length", "0"))
            req = json.loads(self.rfile.read(min(n, 20000)) or b"{}")
            text = str(req.get("text", "")).strip()[:1000]
            if not text:
                return self._json(400, {"error": "пустой текст"})
            wav = synth(str(req.get("voice", "")), req.get("rate", 1), text)
        except UnknownVoice as e:
            return self._json(404, {"error": str(e)})
        except RuntimeError as e:
            return self._json(503, {"error": str(e)})
        except Exception as e:
            log.exception("synth")
            return self._json(500, {"error": str(e)})
        self.send_response(200)
        self.send_header("Content-Type", "audio/wav")
        self.send_header("Content-Length", str(len(wav)))
        self.end_headers()
        self.wfile.write(wav)

    def log_message(self, fmt, *args):  # quiet
        pass


if __name__ == "__main__":
    logging.basicConfig(level=logging.INFO, format="%(asctime)s %(levelname)s %(message)s")
    os.makedirs(MODELS, exist_ok=True)
    threading.Thread(target=lambda: (prepare_piper(), prepare_vosk()), daemon=True).start()
    log.info("listening :%d", PORT)
    ThreadingHTTPServer(("0.0.0.0", PORT), H).serve_forever()
