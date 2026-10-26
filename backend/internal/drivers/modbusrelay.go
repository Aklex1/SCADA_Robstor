package drivers

import (
	"encoding/binary"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Modbus relays on an RS-485 line behind a converter (the same relay modules as the restaurant heating on the
// JetHub, 9600 8N1): coil 0 = the relay (read fn 1, write fn 5 0xFF00 / 0x0000).
// Service (admin, one relay on the line): the address is read with a broadcast fn 3 register 0 (the relay answers
// as slave 0, address in the low byte) and set with a broadcast fn 16 register 0 = new address (low byte; the
// relay echoes the request).
// Broadcasts need RTU frames (rtu+tcp:// — the converter in transparent «TCP server» mode).

type mbCoil struct {
	ref         string
	slave, coil int
}

func parseCoilRef(ref string) (mbCoil, bool) {
	rest, ok := strings.CutPrefix(ref, "coil:")
	if !ok {
		return mbCoil{}, false
	}
	p := strings.Split(rest, ":")
	slave, err := strconv.Atoi(p[0])
	if err != nil || slave < 1 || slave > 247 || len(p) > 2 {
		return mbCoil{}, false
	}
	c := mbCoil{ref: ref, slave: slave}
	if len(p) == 2 {
		if c.coil, err = strconv.Atoi(p[1]); err != nil || c.coil < 0 || c.coil > 65535 {
			return mbCoil{}, false
		}
	}
	return c, true
}

func (m *Modbus) readCoil(c mbCoil) (Update, error) {
	resp, err := m.request(c.slave, []byte{1, byte(c.coil >> 8), byte(c.coil), 0, 1})
	if err == nil && (len(resp) < 3 || resp[1] < 1) {
		err = fmt.Errorf("короткий ответ")
	}
	if err != nil {
		u := Update{Ref: c.ref, Value: "unavailable", Available: false}
		var ex *mbException
		if errors.As(err, &ex) {
			u.Attrs = map[string]any{"error": ex.Error()}
		}
		return u, err
	}
	v := "off"
	if resp[2]&1 != 0 {
		v = "on"
	}
	return Update{Ref: c.ref, Value: v, Available: true}, nil
}

func (m *Modbus) writeCoil(c mbCoil, on bool) error {
	val := byte(0)
	if on {
		val = 0xFF
	}
	_, err := m.request(c.slave, []byte{5, byte(c.coil >> 8), byte(c.coil), val, 0})
	return err
}

// commandCoil: switch, then read back (the state shown is what the relay reports).
func (m *Modbus) commandCoil(c mbCoil, cmd Command) error {
	var on bool
	switch cmd.Action {
	case "on", "open":
		on = true
	case "off", "close":
	case "toggle":
		u, err := m.readCoil(c)
		if err != nil {
			return fmt.Errorf("реле %d: %v", c.slave, err)
		}
		on = u.Value != "on"
	default:
		return fmt.Errorf("реле: команда %q не поддерживается", cmd.Action)
	}
	if err := m.writeCoil(c, on); err != nil {
		return fmt.Errorf("реле %d: %v", c.slave, err)
	}
	u, err := m.readCoil(c)
	m.mu.Lock()
	sink := m.sink
	m.mu.Unlock()
	if sink != nil {
		sink(u)
	}
	if err == nil && (u.Value == "on") != on {
		return fmt.Errorf("реле %d не переключилось", c.slave)
	}
	return nil
}

// RelayTest: the service window — read (op "read") or switch ("on" / "off") the relay at an address.
func (m *Modbus) RelayTest(slave int, op string) (string, error) {
	c := mbCoil{ref: "coil:" + strconv.Itoa(slave), slave: slave}
	if slave < 1 || slave > 247 {
		return "", fmt.Errorf("адрес 1…247")
	}
	if op == "on" || op == "off" {
		if err := m.writeCoil(c, op == "on"); err != nil {
			return "", err
		}
	}
	u, err := m.readCoil(c)
	if err != nil {
		return "", err
	}
	m.PollNow() // a configured device at this address updates at once
	return u.Value, nil
}

// RelayScan: which addresses 1…to answer (several relays may be on the line).
func (m *Modbus) RelayScan(to int) ([]map[string]any, error) {
	if to < 1 || to > 247 {
		return nil, fmt.Errorf("адрес 1…247")
	}
	out := []map[string]any{}
	for a := 1; a <= to; a++ {
		u, err := m.readCoil(mbCoil{ref: "scan", slave: a})
		if isLinkErr(err) {
			return out, err
		}
		if err == nil {
			out = append(out, map[string]any{"address": a, "state": u.Value})
		}
	}
	return out, nil
}

func (m *Modbus) Rtu() bool { return m.rtu }

// RelayReadAddress: broadcast — only ONE relay may be on the line.
func (m *Modbus) RelayReadAddress() (int, error) {
	if !m.rtu {
		return 0, fmt.Errorf("чтение адреса широковещательно — только в режиме rtu+tcp:// (конвертер в прозрачном режиме)")
	}
	resp, err := m.request(0, []byte{3, 0, 0, 0, 1})
	if err != nil {
		return 0, fmt.Errorf("нет ответа — на линии должно быть одно реле (%v)", err)
	}
	if len(resp) < 4 || resp[1] != 2 {
		return 0, fmt.Errorf("неверный ответ")
	}
	return int(resp[3]), nil
}

// RelaySetAddress: broadcast, no answer — only ONE relay may be on the line.
func (m *Modbus) RelaySetAddress(addr int) error {
	if !m.rtu {
		return fmt.Errorf("смена адреса широковещательно — только в режиме rtu+tcp:// (конвертер в прозрачном режиме)")
	}
	if addr < 1 || addr > 247 {
		return fmt.Errorf("адрес 1…247")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.connLocked(); err != nil {
		return err
	}
	frame := []byte{0, 16, 0, 0, 0, 1, 2, 0, byte(addr)} // register 0 = address (low byte; checked on the office relay)
	frame = binary.LittleEndian.AppendUint16(frame, crc16(frame))
	_ = m.conn.SetDeadline(time.Now().Add(m.timeout))
	if _, err := m.conn.Write(frame); err != nil {
		m.conn.Close()
		m.conn = nil
		return linkErr{err}
	}
	time.Sleep(700 * time.Millisecond)
	m.drainLocked()
	return nil
}

// drainLocked drops whatever is in the socket (late or unexpected answers).
func (m *Modbus) drainLocked() {
	if m.conn == nil {
		return
	}
	buf := make([]byte, 256)
	for i := 0; i < 20; i++ {
		_ = m.conn.SetReadDeadline(time.Now().Add(150 * time.Millisecond))
		if n, err := m.conn.Read(buf); err != nil || n == 0 {
			break
		}
	}
	_ = m.conn.SetDeadline(time.Time{})
}
