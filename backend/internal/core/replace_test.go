package core

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"testing"
)

func TestInspectBackupTar(t *testing.T) {
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(zw)
	add := func(name, body string) {
		_ = tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(body)), Typeflag: tar.TypeReg})
		_, _ = tw.Write([]byte(body))
	}
	add("etc/mosquitto/conf.d/lan.conf", "listener 1883\n")
	add("opt/kitchen-bridge/config.json", `{"port": "/dev/serial/by-id/usb-Silicon_Labs_CP2105_X-if00-port0"}`)
	add("opt/zigbee2mqtt/data/configuration.yaml", "serial:\n  port: /dev/serial/by-id/usb-ITead_Sonoff_Zigbee_3.0_USB_Dongle_Plus_1-if00-port0\n")
	add("etc/systemd/system/kitchen-modbus-bridge.service", "ExecStart=/usr/bin/python3 /opt/kitchen-bridge/modbus_mqtt_bridge.py\n")
	_ = tw.Close()
	_ = zw.Close()

	var s BackupSet
	inspectTar(buf.Bytes(), &s)
	if !s.HasZ2M || len(s.Apps) != 1 || s.Apps[0] != "opt/kitchen-bridge" {
		t.Fatalf("apps/z2m: %+v", s)
	}
	if len(s.Units) != 1 || s.Units[0] != "kitchen-modbus-bridge.service" {
		t.Fatalf("units: %v", s.Units)
	}
	if len(s.Ports) != 2 {
		t.Fatalf("ports: %v", s.Ports)
	}
	if hostOf("tcp://172.16.55.116:1883") != "172.16.55.116" || hostOf("http://172.16.50.27:8123") != "172.16.50.27" {
		t.Fatal("hostOf")
	}
	if normMAC("10-27-BE-08-74-D9") != "10:27:be:08:74:d9" {
		t.Fatal("normMAC")
	}
}
