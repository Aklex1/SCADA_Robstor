#!/usr/bin/env python3
"""
MQTT bridge: Modbus relays + Zigbee2MQTT sensors -> heating/<location>/<node>/...

Runs inside app.py (shares serial_lock via read_state/set_relay),
so the web panel and MQTT never collide on /dev/ttyUSB0.

Topics (prefix "heating"):
  heating/bridge/status                     online|offline      (retained, LWT)
  heating/bridge/map                        JSON of all nodes   (retained)
  heating/<loc>/temperature                 21.4                (retained)
  heating/<loc>/humidity                    35                  (retained)
  heating/<loc>/sensor                      full Z2M JSON       (retained)
  heating/<loc>/<node>/state                ON|OFF              (retained)
  heating/<loc>/<node>/availability         online|offline      (retained)
  heating/<loc>/<node>/set             <-   ON|OFF|1|0|true|false
  heating/<loc>/valves/set             <-   ON|OFF  (all valves of location)
  heating/<loc>/valves/state                ON|OFF|MIXED        (retained)
"""

import json
import os
import threading
import time

import paho.mqtt.client as mqtt


MAP_FILE = "/opt/modbus-relay/heating_map.json"

POLL_INTERVAL = 10       # seconds between full relay polls
ERRORS_TO_OFFLINE = 3    # consecutive Modbus errors before "offline"


class Bridge:

    def __init__(self, read_state, set_relay, log=None):

        self.read_state = read_state
        self.set_relay = set_relay
        self.log = log or (lambda m: print(m, flush=True))

        with open(MAP_FILE, "r", encoding="utf-8") as f:
            self.cfg = json.load(f)

        self.prefix = self.cfg.get("prefix", "heating")
        self.baudrate = int(self.cfg.get("baudrate", 9600))

        # node key "<loc>/<node>" -> dict(address, kind, state, errors, online)
        self.nodes = {}
        # z2m friendly name -> location
        self.sensors = {}

        for loc, spec in self.cfg["locations"].items():

            if spec.get("sensor"):
                self.sensors[spec["sensor"]] = loc

            for node, address in spec.get("nodes", {}).items():
                self.nodes[f"{loc}/{node}"] = {
                    "location": loc,
                    "node": node,
                    "address": int(address),
                    "kind": "fan" if node == "fan" else "valve",
                    "state": None,
                    "errors": 0,
                    "online": None,
                }

        # extra Modbus relays added from the SCADA ("add device"): heating/_raw/<addr>/...
        for addr in self.cfg.get("raw", []):
            self._add_raw_node(int(addr))

        # location -> last Z2M payload (temperature, humidity, battery, _received)
        self.sensor_data = {}

        self.cmd_lock = threading.Lock()

        m = self.cfg["mqtt"]

        self.client = mqtt.Client(
            mqtt.CallbackAPIVersion.VERSION2,
            client_id="heating-bridge"
        )
        self.client.username_pw_set(m["user"], m["password"])
        self.client.will_set(
            f"{self.prefix}/bridge/status", "offline", qos=1, retain=True
        )
        self.client.on_connect = self.on_connect
        self.client.on_message = self.on_message
        self.client.reconnect_delay_set(1, 30)
        self.mqtt_host = m.get("host", "localhost")
        self.mqtt_port = int(m.get("port", 1883))

    def _add_raw_node(self, addr):
        self.nodes[f"_raw/{addr}"] = {
            "location": "_raw",
            "node": str(addr),
            "address": addr,
            "kind": "raw",
            "state": None,
            "errors": 0,
            "online": None,
        }

    def handle_admin(self, payload):
        # heating/_admin/raw/set  {"add": 23} | {"remove": 23}
        req = json.loads(payload)
        used = {n["address"] for n in self.nodes.values()}
        raw = [int(a) for a in self.cfg.get("raw", [])]
        if "add" in req:
            addr = int(req["add"])
            if not 1 <= addr <= 247:
                raise ValueError("address 1..247")
            if addr in used:
                self.log(f"[admin] address {addr} already polled")
                return
            raw.append(addr)
            self._add_raw_node(addr)
        elif "remove" in req:
            addr = int(req["remove"])
            if addr in raw:
                raw.remove(addr)
                self.nodes.pop(f"_raw/{addr}", None)
        self.cfg["raw"] = sorted(set(raw))
        tmp = MAP_FILE + ".tmp"
        with open(tmp, "w", encoding="utf-8") as f:
            json.dump(self.cfg, f, ensure_ascii=False, indent=2)
        os.replace(tmp, MAP_FILE)
        self.log(f"[admin] raw relays: {self.cfg['raw']}")

    # --------------------------------------------------------
    # MQTT
    # --------------------------------------------------------

    def pub(self, topic, payload, retain=True):
        self.client.publish(
            f"{self.prefix}/{topic}", payload, qos=1, retain=retain
        )

    def on_connect(self, client, userdata, flags, reason_code, properties):

        self.log(f"[mqtt] connected: {reason_code}")

        self.pub("bridge/status", "online")
        self.pub("bridge/map", json.dumps(self.describe(), ensure_ascii=False))

        client.subscribe(f"{self.prefix}/+/+/set", qos=1)
        # Own retained sensor JSON: restores the cache after a restart
        client.subscribe(f"{self.prefix}/+/sensor", qos=0)
        for name in self.sensors:
            client.subscribe(f"zigbee2mqtt/{name}", qos=0)

        # Re-publish known states after reconnect
        for key, n in list(self.nodes.items()):
            if n["state"] is not None:
                self.pub(f"{key}/state", "ON" if n["state"] else "OFF")
            if n["online"] is not None:
                self.pub(f"{key}/availability",
                         "online" if n["online"] else "offline")

    def on_message(self, client, userdata, msg):

        try:
            if msg.topic.startswith("zigbee2mqtt/"):
                self.handle_sensor(msg.topic.split("/", 1)[1], msg.payload)
            elif msg.topic.endswith("/sensor"):
                loc = msg.topic.split("/")[1]
                if loc in self.cfg["locations"] and loc not in self.sensor_data:
                    self.sensor_data[loc] = json.loads(msg.payload)
            else:
                self.handle_command(msg.topic, msg.payload)
        except Exception as e:
            self.log(f"[mqtt] error on {msg.topic}: {e}")

    # --------------------------------------------------------
    # SENSORS
    # --------------------------------------------------------

    def handle_sensor(self, name, payload):

        loc = self.sensors.get(name)
        if not loc:
            return

        data = json.loads(payload)
        data["_received"] = time.time()
        self.sensor_data[loc] = data

        self.pub(f"{loc}/sensor", json.dumps(data))

        if "temperature" in data:
            self.pub(f"{loc}/temperature", str(data["temperature"]))
        if "humidity" in data:
            self.pub(f"{loc}/humidity", str(data["humidity"]))
        if "battery" in data:
            self.pub(f"{loc}/battery", str(data["battery"]))

    # --------------------------------------------------------
    # COMMANDS
    # --------------------------------------------------------

    @staticmethod
    def parse_bool(payload):

        p = payload.decode("utf-8", "ignore").strip().lower()

        if p in ("on", "1", "true"):
            return True
        if p in ("off", "0", "false"):
            return False

        raise ValueError(f"bad payload {p!r}")

    def handle_command(self, topic, payload):

        # heating/<loc>/<node>/set
        parts = topic.split("/")
        if len(parts) != 4:
            return

        loc, node = parts[1], parts[2]
        if loc == "_admin":
            self.handle_admin(payload)
            return
        state = self.parse_bool(payload)

        if node == "valves":
            targets = [
                k for k, n in self.nodes.items()
                if n["location"] == loc and n["kind"] == "valve"
            ]
        else:
            targets = [f"{loc}/{node}"] if f"{loc}/{node}" in self.nodes else []

        if not targets:
            self.log(f"[cmd] unknown target {topic}")
            return

        # Commands run in a worker thread so MQTT loop is never blocked
        threading.Thread(
            target=self.apply, args=(targets, state), daemon=True
        ).start()

    def apply(self, keys, state):

        with self.cmd_lock:
            for key in keys:
                n = self.nodes[key]
                try:
                    self.set_relay(n["address"], self.baudrate, state)
                    actual = self.read_state(n["address"], self.baudrate)
                    self.log(f"[cmd] {key} (ID{n['address']}) -> "
                             f"{'ON' if actual else 'OFF'}")
                    self.update(key, actual)
                except Exception as e:
                    self.log(f"[cmd] {key} (ID{n['address']}) failed: {e}")
                    self.fail(key)

            self.publish_groups()

    # --------------------------------------------------------
    # STATE
    # --------------------------------------------------------

    def update(self, key, state):

        n = self.nodes[key]
        n["errors"] = 0

        if n["online"] is not True:
            n["online"] = True
            self.pub(f"{key}/availability", "online")

        if n["state"] != state:
            n["state"] = state
            self.pub(f"{key}/state", "ON" if state else "OFF")

    def fail(self, key):

        n = self.nodes[key]
        n["errors"] += 1

        if n["errors"] >= ERRORS_TO_OFFLINE and n["online"] is not False:
            n["online"] = False
            self.pub(f"{key}/availability", "offline")

    def publish_groups(self):

        by_loc = {}
        for n in self.nodes.values():
            if n["kind"] == "valve":
                by_loc.setdefault(n["location"], []).append(n["state"])

        for loc, states in by_loc.items():
            if all(s is True for s in states):
                v = "ON"
            elif all(s is False for s in states):
                v = "OFF"
            else:
                v = "MIXED"
            self.pub(f"{loc}/valves/state", v)

    def poll_loop(self):

        while True:
            for key, n in list(self.nodes.items()):
                with self.cmd_lock:
                    try:
                        self.update(
                            key, self.read_state(n["address"], self.baudrate)
                        )
                    except Exception:
                        self.fail(key)
            self.publish_groups()
            time.sleep(POLL_INTERVAL)

    def snapshot(self):

        out = {}
        for loc, spec in self.cfg["locations"].items():
            s = self.sensor_data.get(loc, {})
            out[loc] = {
                "title": spec.get("title", loc),
                "temperature": s.get("temperature"),
                "humidity": s.get("humidity"),
                "battery": s.get("battery"),
                "received": s.get("_received"),
                "nodes": [
                    {
                        "node": node,
                        "modbus_id": int(addr),
                        "kind": "fan" if node == "fan" else "valve",
                        "state": self.nodes[f"{loc}/{node}"]["state"],
                        "online": self.nodes[f"{loc}/{node}"]["online"],
                    }
                    for node, addr in spec.get("nodes", {}).items()
                ],
            }
        return out

    def describe(self):

        out = {}
        for loc, spec in self.cfg["locations"].items():
            out[loc] = {
                "title": spec.get("title", loc),
                "sensor": spec.get("sensor"),
                "nodes": {
                    node: {"modbus_id": addr,
                           "kind": "fan" if node == "fan" else "valve"}
                    for node, addr in spec.get("nodes", {}).items()
                },
            }
        return out

    # --------------------------------------------------------

    def start(self):

        self.client.connect_async(self.mqtt_host, self.mqtt_port, keepalive=30)
        self.client.loop_start()

        threading.Thread(target=self.poll_loop, daemon=True).start()

        self.log(f"[mqtt] bridge started: {len(self.nodes)} relays, "
                 f"{len(self.sensors)} sensors")


def start(read_state, set_relay):

    try:
        bridge = Bridge(read_state, set_relay)
        bridge.start()
        return bridge
    except Exception as e:
        print(f"[mqtt] bridge NOT started: {e}", flush=True)
        return None
