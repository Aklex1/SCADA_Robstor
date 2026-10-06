# ROBSTOR SCADA — speech synthesis service for the voice assistant «Искра» (Linux server).
# Piper (ru: Ирина, Денис, Дмитрий) + Vosk TTS (ru, 5 voices). Models are downloaded on first start to /models
# (a volume, ~1 GB) and kept there. API: GET /voices, POST /synth {voice, rate, text} -> audio/wav.
FROM python:3.11-slim
RUN pip install --no-cache-dir "piper-tts==1.2.0" "vosk-tts==0.3.61"
WORKDIR /app
COPY server.py ru_numbers.py /app/
ENV MODELS=/models PORT=5002
EXPOSE 5002
CMD ["python", "-u", "/app/server.py"]
