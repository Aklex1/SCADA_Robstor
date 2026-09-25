#!/usr/bin/env python3
"""Modbus RTU (RS-485) <-> MQTT bridge. No control logic: ROBSTOR SCADA decides, this only polls and writes.

Topics (base from config, e.g. "kitchen/modbus"):
  <base>/bridge/state              online | offline (retained, LWT)
  <base>/<slave>/<reg>             polled holding register value, int (retained)
  <base>/<slave>/online            true | false — the slave answers (retained)
  <base>/<slave>/<reg>/set         write single register (FC06), payload: int
  <base>/bridge/test/set           line test (SCADA service button), payload JSON:
                                   {"slaves":[10,12], "scan_to":0, "all_ports":false, "reg":8192}
  <base>/bridge/test/result        test result JSON (per port, per slave: ok | exception | garbage | silent)
  <base>/bridge/config             this bridge's config.json (retained; saved by the SCADA controller backup)
Config: /opt/kitchen-bridge/config.json (see config.example.json next to this file).
Deps: python3-serial, python3-paho-mqtt (Debian packages).
"""
import glob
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


def probe(ser, slave, reg):
    """One raw read with classification (the line test must tell silence from noise)."""
    req = struct.pack(">BBHH", slave, 3, reg, 1)
    ser.reset_input_buffer()
    ser.write(req + crc16(req))
    time.sleep(0.05)
    r = ser.read(7)
    time.sleep(0.05)
    r += ser.read(ser.in_waiting or 0)
    res = {"slave": slave, "rx": r.hex()}
    if not r:
        res["status"] = "silent"
    elif len(r) >= 7 and r[0] == slave and r[1] == 3 and crc16(r[:5]) == r[5:7]:
        res["status"], res["value"] = "ok", struct.unpack(">H", r[3:5])[0]
    elif len(r) >= 5 and r[0] == slave and r[1] == 0x83 and crc16(r[:3]) == r[3:5]:
        res["status"], res["value"] = "exception", r[2]
    elif r == req + crc16(req):
        res["status"] = "echo"
    else:
        res["status"] = "garbage"
    return res


def line_test(bus, main_port, req, cfg):
    slaves = [int(x) for x in req.get("slaves") or []]
    scan_to = max(0, min(int(req.get("scan_to") or 0), 247))
    reg = int(req.get("reg") or cfg.get("test_reg", 0x2002))  # read-only status register
    targets = sorted(set(slaves) | set(range(1, scan_to + 1)))
    ports = [main_port]
    if req.get("all_ports"):
        extra = [p for p in sorted(glob.glob("/dev/serial/by-id/*")) if "Zigbee" not in p and "zigbee" not in p]
        ports += [p for p in extra if os.path.realpath(p) != os.path.realpath(main_port)]
    out = {"at": time.strftime("%Y-%m-%dT%H:%M:%S"), "baud": cfg.get("baud", 9600), "parity": cfg.get("parity", "N"), "ports": []}
    for port in ports:
        pr = {"port": port, "tty": os.path.realpath(port), "main": port == main_port, "results": []}
        try:
            if port == main_port:
                with bus.lock:
                    bus._open()
                    for sl in targets:
                        pr["results"].append(probe(bus.ser, sl, reg))
            else:
                with serial.Serial(port, cfg.get("baud", 9600), bytesize=8, parity=cfg.get("parity", "N"), stopbits=1, timeout=0.3) as ser:
                    for sl in targets:
                        pr["results"].append(probe(ser, sl, reg))
        except Exception as e:
            pr["error"] = str(e)
        out["ports"].append(pr)
    return out


def main():
    cfg = json.load(open(CFG_PATH, encoding="utf-8"))
    base = cfg["mqtt"].get("base", "kitchen/modbus").strip("/")
    bus = Bus(cfg["port"], cfg.get("baud", 9600), cfg.get("parity", "N"), cfg.get("timeout", 0.5))
    points = [(int(p["slave"]), int(p["reg"])) for p in cfg["points"] if p.get("poll", True)]  # write-only regs: "poll": false
    writable = {(int(p["slave"]), int(p["reg"])) for p in cfg["points"] if p.get("write")}
    poll = float(cfg.get("poll_s", 2))
    last, online = {}, {}

    cl = mqtt.Client(client_id=f"modbus-bridge-{os.getpid()}", clean_session=True)
    cl.will_set(f"{base}/bridge/state", "offline", qos=1, retain=True)

    def on_connect(c, *_):
        log.info("mqtt connected")
        c.publish(f"{base}/bridge/state", "online", qos=1, retain=True)
        c.publish(f"{base}/bridge/config", json.dumps(cfg, ensure_ascii=False), qos=1, retain=True)
        c.subscribe(f"{base}/+/+/set", qos=1)
        c.subscribe(f"{base}/bridge/test/set", qos=1)
        last.clear()
        online.clear()

    def run_test(c, payload):
        try:
            req = json.loads(payload or "{}")
            log.info("line test %s", req)
            res = line_test(bus, cfg["port"], req, cfg)
        except Exception as e:
            res = {"at": time.strftime("%Y-%m-%dT%H:%M:%S"), "error": str(e), "ports": []}
        c.publish(f"{base}/bridge/test/result", json.dumps(res, ensure_ascii=False), qos=1, retain=True)
        log.info("line test done")

    def on_message(c, _u, m):
        if m.topic == f"{base}/bridge/test/set":
            threading.Thread(target=run_test, args=(c, m.payload.decode()), daemon=True).start()
            return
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
