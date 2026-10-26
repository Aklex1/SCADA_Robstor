package drivers

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Modbus: SCADA polls a Modbus device itself, over the network:
//   tcp://192.168.1.50:502      — Modbus TCP (a converter RS-485 ↔ Ethernet in «Modbus TCP gateway» mode,
//                                 or an intermediate controller / PLC that serves the values as a Modbus TCP server)
//   rtu+tcp://192.168.1.50:4001 — RTU frames over a TCP socket (a «transparent» serial server)
// Query options: ?poll=5 (seconds), ?timeout=2 (seconds).
// Refs: "mb:<slave>:<fn>:<address>:<type>", fn 3 = holding, 4 = input; type u16 | i16 | f32 | f32w (float, words swapped).
//       "coil:<slave>[:<coil>]" — a relay (coil, default 0): read fn 1, on/off fn 5 (modbusrelay.go).

type mbItem struct {
	ref       string
	slave, fn int
	addr, n   int
	typ       string
}

type mbGroup struct {
	slave, fn, addr, n int
	items              []mbItem
}

type Modbus struct {
	name    string
	addr    string
	rtu     bool
	poll    time.Duration
	timeout time.Duration
	log     *slog.Logger

	mu     sync.Mutex // the connection: one request at a time
	conn   net.Conn
	tid    uint16
	items  []mbItem
	groups []mbGroup
	single map[string]bool // groups that failed with an exception are read item by item
	kick   chan struct{}
	coils  []mbCoil
	sink   Sink
}

func NewModbus(name, rawURL string, log *slog.Logger) (*Modbus, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Host == "" {
		return nil, fmt.Errorf("адрес вида tcp://IP:502 или rtu+tcp://IP:порт")
	}
	m := &Modbus{name: name, addr: u.Host, poll: 5 * time.Second, timeout: 2 * time.Second, log: log.With("modbus", name),
		single: map[string]bool{}, kick: make(chan struct{}, 1)}
	switch u.Scheme {
	case "tcp", "modbus":
	case "rtu+tcp", "rtutcp":
		m.rtu = true
	default:
		return nil, fmt.Errorf("схема адреса: tcp:// (Modbus TCP) или rtu+tcp:// (RTU через TCP)")
	}
	if !strings.Contains(m.addr, ":") {
		m.addr += ":502"
	}
	if v, err := strconv.ParseFloat(u.Query().Get("poll"), 64); err == nil && v >= 1 && v <= 600 {
		m.poll = time.Duration(v * float64(time.Second))
	}
	if v, err := strconv.ParseFloat(u.Query().Get("timeout"), 64); err == nil && v >= 0.2 && v <= 30 {
		m.timeout = time.Duration(v * float64(time.Second))
	}
	return m, nil
}

func (m *Modbus) Name() string { return m.name }

func parseMbRef(ref string) (mbItem, bool) {
	p := strings.Split(ref, ":")
	if len(p) != 5 || p[0] != "mb" {
		return mbItem{}, false
	}
	slave, e1 := strconv.Atoi(p[1])
	fn, e2 := strconv.Atoi(p[2])
	addr, e3 := strconv.Atoi(p[3])
	if e1 != nil || e2 != nil || e3 != nil || (fn != 3 && fn != 4) || slave < 0 || slave > 255 || addr < 0 || addr > 65535 {
		return mbItem{}, false
	}
	it := mbItem{ref: ref, slave: slave, fn: fn, addr: addr, n: 1, typ: p[4]}
	switch it.typ {
	case "u16", "i16":
	case "f32", "f32w":
		it.n = 2
	default:
		return mbItem{}, false
	}
	return it, true
}

// Watch: refs of the plant; contiguous registers are read in one request.
func (m *Modbus) Watch(refs []string) {
	var items []mbItem
	for _, r := range refs {
		if it, ok := parseMbRef(r); ok {
			items = append(items, it)
		}
	}
	sort.Slice(items, func(i, j int) bool {
		a, b := items[i], items[j]
		if a.slave != b.slave {
			return a.slave < b.slave
		}
		if a.fn != b.fn {
			return a.fn < b.fn
		}
		return a.addr < b.addr
	})
	var groups []mbGroup
	for _, it := range items {
		if k := len(groups) - 1; k >= 0 {
			g := &groups[k]
			end := g.addr + g.n
			if g.slave == it.slave && g.fn == it.fn && it.addr <= end+4 && it.addr+it.n-g.addr <= 100 {
				if e := it.addr + it.n; e > end {
					g.n = e - g.addr
				}
				g.items = append(g.items, it)
				continue
			}
		}
		groups = append(groups, mbGroup{slave: it.slave, fn: it.fn, addr: it.addr, n: it.n, items: []mbItem{it}})
	}
	var coils []mbCoil
	for _, r := range refs {
		if c, ok := parseCoilRef(r); ok {
			coils = append(coils, c)
		}
	}
	m.mu.Lock()
	m.items, m.groups, m.coils = items, groups, coils
	m.mu.Unlock()
	m.PollNow()
}

// PollNow: read everything at once (after a write).
func (m *Modbus) PollNow() {
	select {
	case m.kick <- struct{}{}:
	default:
	}
}

func (m *Modbus) Run(ctx context.Context, sink Sink, online func(bool)) {
	m.mu.Lock()
	m.sink = sink
	m.mu.Unlock()
	up := false
	set := func(v bool) {
		if v != up {
			up = v
			online(v)
		}
	}
	t := time.NewTicker(m.poll)
	defer t.Stop()
	for {
		ok := m.pollOnce(ctx, sink)
		set(ok)
		if !ok {
			m.mu.Lock()
			for _, it := range m.items {
				sink(Update{Ref: it.ref, Value: "unavailable", Available: false})
			}
			for _, c := range m.coils {
				sink(Update{Ref: c.ref, Value: "unavailable", Available: false})
			}
			m.mu.Unlock()
		}
		select {
		case <-ctx.Done():
			m.mu.Lock()
			if m.conn != nil {
				m.conn.Close()
				m.conn = nil
			}
			m.mu.Unlock()
			return
		case <-t.C:
		case <-m.kick:
		}
	}
}

// pollOnce: false = no connection with the gateway (device errors are per register).
func (m *Modbus) pollOnce(ctx context.Context, sink Sink) bool {
	m.mu.Lock()
	groups := append([]mbGroup(nil), m.groups...)
	coils := append([]mbCoil(nil), m.coils...)
	m.mu.Unlock()
	if len(groups) == 0 && len(coils) == 0 {
		return m.ensureConn() == nil
	}
	linkOK := false
	for _, c := range coils {
		if ctx.Err() != nil {
			return linkOK
		}
		u, err := m.readCoil(c)
		if err == nil || !isLinkErr(err) {
			linkOK = true
		}
		sink(u)
		if isLinkErr(err) {
			return false
		}
	}
	for _, g := range groups {
		if ctx.Err() != nil {
			return linkOK
		}
		key := fmt.Sprintf("%d/%d/%d", g.slave, g.fn, g.addr)
		parts := []mbGroup{g}
		if m.single[key] && len(g.items) > 1 {
			parts = nil
			for _, it := range g.items {
				parts = append(parts, mbGroup{slave: it.slave, fn: it.fn, addr: it.addr, n: it.n, items: []mbItem{it}})
			}
		}
		for _, p := range parts {
			regs, err := m.read(p.slave, p.fn, p.addr, p.n)
			var ex *mbException
			switch {
			case err == nil:
				linkOK = true
				for _, it := range p.items {
					off := it.addr - p.addr
					sink(decodeMb(it, regs[off:off+it.n]))
				}
			case errors.As(err, &ex):
				linkOK = true
				if len(p.items) > 1 {
					m.single[key] = true // an illegal address inside the block: read one by one
				}
				for _, it := range p.items {
					sink(Update{Ref: it.ref, Value: "unavailable", Available: false, Attrs: map[string]any{"error": ex.Error()}})
				}
			default:
				m.log.Debug("modbus read", "slave", p.slave, "addr", p.addr, "err", err)
				for _, it := range p.items {
					sink(Update{Ref: it.ref, Value: "unavailable", Available: false})
				}
				if isLinkErr(err) {
					return false
				}
			}
		}
	}
	return linkOK
}

func decodeMb(it mbItem, r []uint16) Update {
	var v float64
	switch it.typ {
	case "u16":
		v = float64(r[0])
	case "i16":
		v = float64(int16(r[0]))
	case "f32":
		v = float64(math.Float32frombits(uint32(r[0])<<16 | uint32(r[1])))
	case "f32w":
		v = float64(math.Float32frombits(uint32(r[1])<<16 | uint32(r[0])))
	}
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return Update{Ref: it.ref, Value: "unavailable", Available: false}
	}
	v = math.Round(v*1000) / 1000
	return Update{Ref: it.ref, Value: strconv.FormatFloat(v, 'f', -1, 64), Num: &v, Available: true}
}

func (m *Modbus) Command(ctx context.Context, t Target, c Command) error {
	if coil, ok := parseCoilRef(t.Ref); ok {
		return m.commandCoil(coil, c)
	}
	return fmt.Errorf("Modbus: команды прибору — через раздел устройства")
}

// WriteRegisters: function 6 (one register) or 16 (several).
func (m *Modbus) WriteRegisters(ctx context.Context, slave, addr int, vals []uint16) error {
	var pdu []byte
	if len(vals) == 1 {
		pdu = []byte{6, byte(addr >> 8), byte(addr), byte(vals[0] >> 8), byte(vals[0])}
	} else {
		pdu = []byte{16, byte(addr >> 8), byte(addr), 0, byte(len(vals)), byte(len(vals) * 2)}
		for _, v := range vals {
			pdu = append(pdu, byte(v>>8), byte(v))
		}
	}
	_, err := m.request(slave, pdu)
	m.PollNow()
	return err
}

func (m *Modbus) read(slave, fn, addr, n int) ([]uint16, error) {
	resp, err := m.request(slave, []byte{byte(fn), byte(addr >> 8), byte(addr), byte(n >> 8), byte(n)})
	if err != nil {
		return nil, err
	}
	if len(resp) < 2 || int(resp[1]) != n*2 || len(resp) < 2+n*2 {
		return nil, fmt.Errorf("короткий ответ")
	}
	out := make([]uint16, n)
	for i := range out {
		out[i] = binary.BigEndian.Uint16(resp[2+i*2:])
	}
	return out, nil
}

type mbException struct{ code byte }

func (e *mbException) Error() string {
	return map[byte]string{1: "функция не поддерживается", 2: "недопустимый адрес регистра", 3: "недопустимое значение",
		4: "ошибка устройства", 6: "устройство занято", 11: "устройство не отвечает (шлюз)"}[e.code]
}

type linkErr struct{ error }

func isLinkErr(err error) bool { var l linkErr; return errors.As(err, &l) }

func (m *Modbus) ensureConn() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.connLocked()
}

func (m *Modbus) connLocked() error {
	if m.conn != nil {
		return nil
	}
	c, err := net.DialTimeout("tcp", m.addr, m.timeout+time.Second)
	if err != nil {
		return linkErr{err}
	}
	m.conn = c
	return nil
}

// request sends one PDU to a slave and returns the response PDU (function code first).
func (m *Modbus) request(slave int, pdu []byte) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for attempt := 0; attempt < 2; attempt++ {
		if err := m.connLocked(); err != nil {
			return nil, err
		}
		resp, err := m.exchange(slave, pdu)
		if err == nil {
			if resp[0]&0x80 != 0 {
				code := byte(0)
				if len(resp) > 1 {
					code = resp[1]
				}
				return nil, &mbException{code}
			}
			return resp, nil
		}
		var to net.Error
		if errors.As(err, &to) && to.Timeout() {
			if m.rtu {
				m.drainLocked() // a late answer must not be taken for the next one
			}
			return nil, err // the device did not answer; the connection itself is fine
		}
		m.conn.Close() // broken stream: reconnect once
		m.conn = nil
		if attempt == 1 {
			return nil, linkErr{err}
		}
	}
	return nil, errors.New("modbus")
}

func (m *Modbus) exchange(slave int, pdu []byte) ([]byte, error) {
	_ = m.conn.SetDeadline(time.Now().Add(m.timeout))
	if m.rtu {
		frame := append([]byte{byte(slave)}, pdu...)
		frame = binary.LittleEndian.AppendUint16(frame, crc16(frame))
		if _, err := m.conn.Write(frame); err != nil {
			return nil, err
		}
		head := make([]byte, 3)
		if _, err := io.ReadFull(m.conn, head); err != nil {
			return nil, err
		}
		var rest int
		switch {
		case head[1]&0x80 != 0:
			rest = 2 // CRC after the exception code
		case head[1] >= 1 && head[1] <= 4: // reads: byte count, data, CRC
			rest = int(head[2]) + 2
		default:
			rest = 5 // echo of a write: addr(2) value/count(2) - 1 already read + CRC
		}
		body := make([]byte, rest)
		if _, err := io.ReadFull(m.conn, body); err != nil {
			return nil, err
		}
		all := append(head, body...)
		if binary.LittleEndian.Uint16(all[len(all)-2:]) != crc16(all[:len(all)-2]) {
			return nil, fmt.Errorf("ошибка CRC")
		}
		return all[1 : len(all)-2], nil
	}
	m.tid++
	frame := make([]byte, 7, 7+len(pdu))
	binary.BigEndian.PutUint16(frame[0:], m.tid)
	binary.BigEndian.PutUint16(frame[4:], uint16(len(pdu)+1))
	frame[6] = byte(slave)
	frame = append(frame, pdu...)
	if _, err := m.conn.Write(frame); err != nil {
		return nil, err
	}
	head := make([]byte, 7)
	for {
		if _, err := io.ReadFull(m.conn, head); err != nil {
			return nil, err
		}
		ln := int(binary.BigEndian.Uint16(head[4:]))
		if ln < 2 || ln > 260 {
			return nil, fmt.Errorf("неверный кадр Modbus TCP")
		}
		body := make([]byte, ln-1)
		if _, err := io.ReadFull(m.conn, body); err != nil {
			return nil, err
		}
		if binary.BigEndian.Uint16(head[0:]) == m.tid {
			return body, nil
		}
		// a late answer to an earlier (timed out) request: skip it
	}
}

func crc16(b []byte) uint16 {
	crc := uint16(0xFFFF)
	for _, x := range b {
		crc ^= uint16(x)
		for i := 0; i < 8; i++ {
			if crc&1 != 0 {
				crc = crc>>1 ^ 0xA001
			} else {
				crc >>= 1
			}
		}
	}
	return crc
}
