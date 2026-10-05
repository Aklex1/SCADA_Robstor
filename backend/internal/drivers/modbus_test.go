package drivers

import (
	"context"
	"encoding/binary"
	"io"
	"log/slog"
	"math"
	"net"
	"sync"
	"testing"
	"time"
)

// fake Modbus TCP server: holding/input registers in one map, slave 25
func fakeServer(t *testing.T, regs map[int]uint16, mu *sync.Mutex) string {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				for {
					h := make([]byte, 7)
					if _, err := io.ReadFull(c, h); err != nil {
						return
					}
					body := make([]byte, int(binary.BigEndian.Uint16(h[4:]))-1)
					io.ReadFull(c, body)
					fn, addr := body[0], int(binary.BigEndian.Uint16(body[1:]))
					var pdu []byte
					mu.Lock()
					switch fn {
					case 3, 4:
						n := int(binary.BigEndian.Uint16(body[3:]))
						if addr == 9999 {
							pdu = []byte{fn | 0x80, 2}
							break
						}
						pdu = []byte{fn, byte(n * 2)}
						for i := 0; i < n; i++ {
							pdu = binary.BigEndian.AppendUint16(pdu, regs[addr+i])
						}
					case 6:
						regs[addr] = binary.BigEndian.Uint16(body[3:])
						pdu = body[:5]
					case 16:
						n := int(binary.BigEndian.Uint16(body[3:]))
						for i := 0; i < n; i++ {
							regs[addr+i] = binary.BigEndian.Uint16(body[6+i*2:])
						}
						pdu = body[:5]
					}
					mu.Unlock()
					out := append([]byte{}, h[:4]...)
					out = binary.BigEndian.AppendUint16(out, uint16(len(pdu)+1))
					out = append(out, h[6])
					c.Write(append(out, pdu...))
				}
			}(c)
		}
	}()
	return ln.Addr().String()
}

func TestModbusTCP(t *testing.T) {
	var mu sync.Mutex
	f := math.Float32bits(-12.5)
	regs := map[int]uint16{512: 61, 513: 0xFFF6, 514: uint16(f), 515: uint16(f >> 16), 520: 2}
	addr := fakeServer(t, regs, &mu)
	m, err := NewModbus("gw", "tcp://"+addr+"?poll=1&timeout=1", slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	m.Watch([]string{"mb:25:4:512:i16", "mb:25:4:513:i16", "mb:25:4:514:f32w", "mb:25:4:520:u16", "mb:25:3:9999:u16"})
	if len(m.groups) != 2 {
		t.Fatalf("groups %d", len(m.groups))
	}
	got := map[string]Update{}
	var gm sync.Mutex
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	online := make(chan bool, 4)
	go m.Run(ctx, func(u Update) { gm.Lock(); got[u.Ref] = u; gm.Unlock() }, func(v bool) { online <- v })
	if !<-online {
		t.Fatal("not online")
	}
	time.Sleep(300 * time.Millisecond)
	gm.Lock()
	chk := func(ref string, want float64) {
		u := got[ref]
		if !u.Available || u.Num == nil || *u.Num != want {
			t.Errorf("%s = %+v, want %v", ref, u, want)
		}
	}
	chk("mb:25:4:512:i16", 61)
	chk("mb:25:4:513:i16", -10)
	chk("mb:25:4:514:f32w", -12.5)
	chk("mb:25:4:520:u16", 2)
	if got["mb:25:3:9999:u16"].Available {
		t.Error("illegal address must be unavailable")
	}
	gm.Unlock()
	if err := m.WriteRegisters(ctx, 25, 526, []uint16{3}); err != nil || regs[526] != 3 {
		t.Fatalf("write6 %v %d", err, regs[526])
	}
	if err := m.WriteRegisters(ctx, 25, 540, []uint16{1, 2}); err != nil || regs[541] != 2 {
		t.Fatalf("write16 %v", err)
	}
}

func TestCRC16(t *testing.T) {
	// 01 03 00 00 00 0A -> CRC C5CD (low byte first: CD C5)
	if c := crc16([]byte{1, 3, 0, 0, 0, 0x0A}); c != 0xCDC5 {
		t.Fatalf("crc %04X", c)
	}
}
