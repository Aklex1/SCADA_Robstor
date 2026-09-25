#!/usr/bin/env python3
"""Modbus RTU (RS-485) <-> MQTT bridge. No control logic: ROBSTOR SCADA decides, this only polls and writes.

Topics (base from config, e.g. "kitchen/modbus"):
  <base>/bridge/state              online | offline (retained, LWT)
  <base>/<slave>/<reg>             polled holding register value, int (retained)
  <base>/<slave>/online            true | false — the slave answers (retained)
  <base>/<slave>/<reg>/set         write single register (FC06), payload: int
Config: /opt/kitchen-bridge/config.json (see config.example.json next to this file).
Deps: python3-serial, python3-paho-mqtt (Debian packages).
"""
import json
import logging
import os
import struct
import sys
import threading
import time

import paho.mqtt.client as mqtt
import serial

CFG_PATH = sys.argv[1] if len(sys.argv) > 1 else "/opt/kitchen-bridge/config.json"
logging.basicConfig(level=logging.INFO, format="%(asctime)s %(levelname)s %(message)s")
log = logging.getLogger("modbus-bridge")


def crc16(data: bytes) -> bytes:
    c = 0xFFFF
    for b in data:
        c ^= b
        for _ in range(8):
            c = (c >> 1) ^ 0xA001 if c & 1 else c >> 1
    return struct.pack("<H", c)


class Bus:
    """One RS-485 line; all transactions serialized."""

    def __init__(self, port, baud, parity, timeout):
        self.lock = threading.Lock()
        self.args = dict(port=port, baudrate=baud, bytesize=8, parity=parity, stopbits=1, timeout=timeout)
        self.ser = None

    def _open(self):
        if self.ser is None or not self.ser.is_open:
            self.ser = serial.Serial(**self.args)

    def _xfer(self, req: bytes, resp_len: int) -> bytes:
        self._open()
        self.ser.reset_input_buffer()
        self.ser.write(req + crc16(req))
        r = self.ser.read(resp_len)
        if len(r) >= 5 and r[1] & 0x80 and crc16(r[:3]) == r[3:5]:
            raise IOError(f"modbus exception {r[2]}")
        if len(r) != resp_len or crc16(r[:-2]) != r[-2:]:
            raise IOError(f"no/invalid reply ({len(r)} bytes)")
        return r

    def read(self, slave, reg, n=1):
        with self.lock:
            try:
                r = self._xfer(struct.pack(">BBHH", slave, 3, reg, n), 5 + 2 * n)
                return list(struct.unpack(">" + "H" * n, r[3:3 + 2 * n]))
            except serial.SerialException:
                self.ser = None
                raise
            finally:
                time.sleep(0.03)  # inter-frame gap

    def write(self, slave, reg, value):
        with self.lock:
            try:
                self._xfer(struct.pack(">BBHH", slave, 6, reg, value & 0xFFFF), 8)
            except serial.SerialException:
                self.ser = None
                raise
            finally:
                time.sleep(0.03)


def main():
    cfg = json.load(open(CFG_PATH, encoding="utf-8"))
    base = cfg["mqtt"].get("base", "kitchen/modbus").strip("/")
    bus = Bus(cfg["port"], cfg.get("baud", 9600), cfg.get("parity", "N"), cfg.get("timeout", 0.5))
    points = [(int(p["slave"]), int(p["reg"])) for p in cfg["points"]]
    writable = {(int(p["slave"]), int(p["reg"])) for p in cfg["points"] if p.get("write")}
    poll = float(cfg.get("poll_s", 2))
    last, online = {}, {}

    cl = mqtt.Client(client_id=f"modbus-bridge-{os.getpid()}", clean_session=True)
    cl.will_set(f"{base}/bridge/state", "offline", qos=1, retain=True)

    def on_connect(c, *_):
        log.info("mqtt connected")
        c.publish(f"{base}/bridge/state", "online", qos=1, retain=True)
        c.subscribe(f"{base}/+/+/set", qos=1)
        last.clear()
        online.clear()

    def on_message(c, _u, m):
        try:
            slave, reg, _ = m.topic[len(base) + 1:].split("/")
            key = (int(slave), int(reg))
            if key not in writable:
                log.warning("write refused (not writable in config): %s", m.topic)
                return
            val = int(float(m.payload.decode().strip()))
            bus.write(key[0], key[1], val)
            log.info("write slave=%s reg=0x%04X value=%s", key[0], key[1], val)
            last.pop(key, None)  # re-publish after the next poll
        except Exception as e:
            log.error("write %s failed: %s", m.topic, e)
            c.publish(f"{base}/bridge/error", f"{m.topic}: {e}", qos=0)

    cl.on_connect, cl.on_message = on_connect, on_message
    cl.connect_async(cfg["mqtt"].get("host", "127.0.0.1"), int(cfg["mqtt"].get("port", 1883)), keepalive=30)
    cl.loop_start()

    fails = {}
    while True:
        for slave in sorted({s for s, _ in points}):
            ok = True
            for s, reg in points:
                if s != slave:
                    continue
                try:
                    v = bus.read(s, reg)[0]
                    if last.get((s, reg)) != v:
                        last[(s, reg)] = v
                        cl.publish(f"{base}/{s}/{reg}", str(v), qos=0, retain=True)
                except Exception as e:
                    ok = False
                    if fails.get(s, 0) % 30 == 0:
                        log.warning("slave %s reg 0x%04X: %s", s, reg, e)
                    break
            fails[slave] = 0 if ok else fails.get(slave, 0) + 1
            if online.get(slave) != ok:
                online[slave] = ok
                cl.publish(f"{base}/{slave}/online", "true" if ok else "false", qos=1, retain=True)
                log.info("slave %s %s", slave, "online" if ok else "offline")
        time.sleep(poll)


if __name__ == "__main__":
    main()
