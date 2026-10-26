package drivers

import (
	"context"
	"encoding/binary"
	"io"
	"log/slog"
	"net"
	"sync"
	"testing"
)

// fakeRelays: an RS-485 line with relays (RTU frames over TCP, transparent converter). Address in the
// broadcast read is answered only when exactly one relay is on the line.
type fakeRelays struct {
	mu    sync.Mutex
	state map[byte]bool
}

func (f *fakeRelays) serve(t *testing.T, ln net.Listener) {
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		go func() {
			defer c.Close()
			for {
				head := make([]byte, 2)
				if _, err := io.ReadFull(c, head); err != nil {
					return
				}
				n := 6 // fn 1/3/5: addr(2) qty/value(2) crc(2)
				if head[1] == 16 {
					n = 9
				}
				body := make([]byte, n)
				if _, err := io.ReadFull(c, body); err != nil {
					return
				}
				req := append(head, body...)
				if binary.LittleEndian.Uint16(req[len(req)-2:]) != crc16(req[:len(req)-2]) {
					t.Errorf("bad crc %x", req)
					return
				}
				f.mu.Lock()
				var resp []byte
				slave := req[0]
				switch {
				case slave == 0 && req[1] == 3 && len(f.state) == 1:
					for a := range f.state {
						resp = []byte{0, 3, 2, 0, a}
					}
				case slave == 0 && req[1] == 16:
					for a, v := range f.state {
						delete(f.state, a)
						f.state[req[8]] = v // value 0x00NN
					}
				case req[1] == 1:
					if v, ok := f.state[slave]; ok {
						b := byte(0)
						if v {
							b = 1
						}
						resp = []byte{slave, 1, 1, b}
					}
				case req[1] == 5:
					if _, ok := f.state[slave]; ok {
						f.state[slave] = req[4] == 0xFF
						resp = req[:6]
					}
				}
				f.mu.Unlock()
				if resp != nil {
					resp = binary.LittleEndian.AppendUint16(append([]byte(nil), resp...), crc16(resp))
					_, _ = c.Write(resp)
				}
			}
		}()
	}
}

func TestModbusRelays(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	f := &fakeRelays{state: map[byte]bool{1: false}}
	go f.serve(t, ln)
	m, err := NewModbus("rs", "rtu+tcp://"+ln.Addr().String()+"?timeout=0.3", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}

	if a, err := m.RelayReadAddress(); err != nil || a != 1 {
		t.Fatalf("read address: %d %v", a, err)
	}
	if err := m.RelaySetAddress(7); err != nil {
		t.Fatal(err)
	}
	if a, err := m.RelayReadAddress(); err != nil || a != 7 {
		t.Fatalf("address after set: %d %v", a, err)
	}
	if st, err := m.RelayTest(7, "on"); err != nil || st != "on" {
		t.Fatalf("test on: %s %v", st, err)
	}
	// a silent address is a device error, not a lost link — the next request still works
	if _, err := m.RelayTest(9, "read"); err == nil || isLinkErr(err) {
		t.Fatalf("silent relay: %v", err)
	}
	f.mu.Lock()
	f.state[3] = true
	f.mu.Unlock()
	found, err := m.RelayScan(10)
	if err != nil || len(found) != 2 || found[0]["address"] != 3 || found[1]["address"] != 7 {
		t.Fatalf("scan: %v %v", found, err)
	}

	// as a device: polled, switched through Command
	got := map[string]string{}
	var gmu sync.Mutex
	sink := func(u Update) { gmu.Lock(); got[u.Ref] = u.Value; gmu.Unlock() }
	m.Watch([]string{"coil:7", "coil:9"})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m.mu.Lock()
	m.sink = sink
	m.mu.Unlock()
	if !m.pollOnce(ctx, sink) {
		t.Fatal("poll: link should be up")
	}
	if got["coil:7"] != "on" || got["coil:9"] != "unavailable" {
		t.Fatalf("poll: %v", got)
	}
	if err := m.Command(ctx, Target{Kind: "fan", Ref: "coil:7"}, Command{Action: "off"}); err != nil {
		t.Fatal(err)
	}
	if got["coil:7"] != "off" || f.state[7] {
		t.Fatalf("command off: %v %v", got, f.state)
	}
	if _, ok := parseCoilRef("coil:0"); ok {
		t.Fatal("coil:0 must be invalid")
	}
}
