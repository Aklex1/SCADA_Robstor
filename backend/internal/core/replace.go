package core

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"scada/internal/store"
)

// Replacement of a failed JetHub from a SCADA backup («Контроллеры» → «Заменить»):
// the admin gives the new controller's IP (and MAC to verify), the root password once,
// chooses the backup and what to install (Zigbee2MQTT, bridges, dongle firmware check);
// SCADA rebuilds it over SSH and switches the controller to the new address.

// ---------------------------------------------------------------- backup inspection

type BackupSet struct {
	Dir      string   `json:"dir"`       // e.g. "2026-09-25_1805"
	HasFiles bool     `json:"has_files"` // jethub_files.tar.gz present (apps, broker, units)
	HasZ2M   bool     `json:"has_z2m"`   // zigbee2mqtt data present (tar or zip)
	HAFull   int64    `json:"ha_full"`   // size of the native Home Assistant archive (0 = none)
	Apps     []string `json:"apps"`      // e.g. "opt/kitchen-bridge"
	Units    []string `json:"units"`     // systemd units in the backup
	Ports    []string `json:"ports"`     // serial ports referenced by configs (to map onto the new device)
}

func (b *CtrlBackups) backupDir(id string) string { return filepath.Join(b.dir, safeDir(id)) }

// Backups lists the backup sets of a controller, newest first.
func (b *CtrlBackups) Backups(id string) []BackupSet {
	ents, _ := os.ReadDir(b.backupDir(id))
	var out []BackupSet
	for _, e := range ents {
		if !e.IsDir() {
			continue
		}
		dir := filepath.Join(b.backupDir(id), e.Name())
		s := BackupSet{Dir: e.Name(), Apps: []string{}, Units: []string{}, Ports: []string{}}
		if _, err := os.Stat(filepath.Join(dir, "zigbee2mqtt_data.zip")); err == nil {
			s.HasZ2M = true
		}
		if fi, err := os.Stat(filepath.Join(dir, haArchive)); err == nil {
			s.HAFull = fi.Size()
		}
		if f, err := os.ReadFile(filepath.Join(dir, "jethub_files.tar.gz")); err == nil && len(f) > 0 {
			s.HasFiles = true
			inspectTar(f, &s)
		}
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Dir > out[j].Dir })
	return out
}

var portRe = regexp.MustCompile(`/dev/(serial/by-id/[A-Za-z0-9_.:\-]+|tty[A-Za-z]+[0-9]+)`)

func inspectTar(tgz []byte, s *BackupSet) {
	zr, err := gzip.NewReader(bytes.NewReader(tgz))
	if err != nil {
		return
	}
	tr := tar.NewReader(zr)
	apps, ports := map[string]bool{}, map[string]bool{}
	for {
		h, err := tr.Next()
		if err != nil {
			break
		}
		name := strings.TrimPrefix(h.Name, "./")
		parts := strings.Split(name, "/")
		switch {
		case strings.HasPrefix(name, "opt/zigbee2mqtt/data"):
			s.HasZ2M = true
		case len(parts) >= 2 && parts[0] == "opt" && parts[1] != "":
			apps["opt/"+parts[1]] = true
		case strings.HasPrefix(name, "etc/systemd/system/") && strings.HasSuffix(name, ".service"):
			s.Units = append(s.Units, strings.TrimPrefix(name, "etc/systemd/system/"))
		}
		if h.Typeflag == tar.TypeReg && h.Size < 1<<20 && !strings.Contains(name, ".example.") && !strings.Contains(name, ".bak") && (strings.HasSuffix(name, ".json") || strings.HasSuffix(name, ".yaml") ||
			strings.HasSuffix(name, ".py") || strings.HasSuffix(name, ".service")) {
			b, _ := io.ReadAll(tr)
			for _, m := range portRe.FindAllString(string(b), -1) {
				if !strings.Contains(m, "XXX") {
					ports[m] = true
				}
			}
		}
	}
	for a := range apps {
		s.Apps = append(s.Apps, a)
	}
	for p := range ports {
		s.Ports = append(s.Ports, p)
	}
	sort.Strings(s.Apps)
	sort.Strings(s.Ports)
	sort.Strings(s.Units)
}

// ---------------------------------------------------------------- probe of the new controller

type ProbeRequest struct {
	IP       string `json:"ip"`
	MAC      string `json:"mac"`
	Password string `json:"password"` // root, used once to install SCADA's key; never stored
}

type ProbeResult struct {
	IP          string      `json:"ip"`
	Reachable   bool        `json:"reachable"`
	MACSeen     string      `json:"mac_seen,omitempty"` // from this host's ARP table (same VLAN only)
	MACMatch    *bool       `json:"mac_match,omitempty"`
	SSH         string      `json:"ssh"` // key | password_installed | no_access
	SSHError    string      `json:"ssh_error,omitempty"`
	Hostname    string      `json:"hostname,omitempty"`
	OS          string      `json:"os,omitempty"`
	Internet    bool        `json:"internet"`
	SerialPorts []string    `json:"serial_ports"`
	Installed   []string    `json:"installed"` // already running services
	Backups     []BackupSet `json:"backups"`
	HA          *HAProbe    `json:"ha,omitempty"` // Home Assistant target
}

func normMAC(m string) string {
	m = strings.ToLower(strings.TrimSpace(m))
	return strings.NewReplacer("-", ":", ".", ":").Replace(m)
}

// arpMAC: MAC of an IP from the local ARP/neighbour table (after a TCP touch).
func arpMAC(ip string) string {
	var out []byte
	if runtime.GOOS == "windows" {
		out, _ = exec.Command("arp", "-a", ip).Output()
	} else {
		out, _ = os.ReadFile("/proc/net/arp")
	}
	re := regexp.MustCompile(`(?i)` + regexp.QuoteMeta(ip) + `\s+(?:0x\S+\s+0x\S+\s+)?([0-9a-f]{2}[-:][0-9a-f]{2}[-:][0-9a-f]{2}[-:][0-9a-f]{2}[-:][0-9a-f]{2}[-:][0-9a-f]{2})`)
	if m := re.FindStringSubmatch(string(out)); m != nil {
		return normMAC(m[1])
	}
	return ""
}

func (c *Controllers) Probe(ctx context.Context, b *CtrlBackups, id string, req ProbeRequest) (ProbeResult, error) {
	rec, ok := c.find(ctx, id)
	if !ok {
		return ProbeResult{}, ErrUnknownNode
	}
	ip := strings.TrimSpace(req.IP)
	if net.ParseIP(ip) == nil {
		return ProbeResult{}, fmt.Errorf("%w: IP-адрес нового контроллера", ErrBadRequest)
	}
	if rec.Type == "ha" {
		res := ProbeResult{IP: ip, SSH: "n/a", SerialPorts: []string{}, Installed: []string{}, Backups: b.Backups(id)}
		p, up := c.probeHA(ctx, ip)
		res.Reachable, res.HA = up, p
		res.MACSeen = arpMAC(ip)
		if req.MAC != "" && res.MACSeen != "" {
			m := normMAC(req.MAC) == res.MACSeen
			res.MACMatch = &m
		}
		return res, nil
	}
	res := ProbeResult{IP: ip, SSH: "no_access", SerialPorts: []string{}, Installed: []string{}, Backups: b.Backups(id)}
	if conn, err := net.DialTimeout("tcp", net.JoinHostPort(ip, "22"), 5*time.Second); err == nil {
		conn.Close()
		res.Reachable = true
	}
	res.MACSeen = arpMAC(ip)
	if req.MAC != "" && res.MACSeen != "" {
		m := normMAC(req.MAC) == res.MACSeen
		res.MACMatch = &m
	}
	if !res.Reachable {
		return res, nil
	}
	cctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	r, err := c.Dial(cctx, ip, "")
	switch {
	case err == nil:
		res.SSH = "key"
	case errors.Is(err, ErrNoSSHKey) && req.Password != "":
		if err := c.InstallKey(cctx, ip, req.Password); err != nil {
			res.SSHError = err.Error()
			return res, nil
		}
		if r, err = c.Dial(cctx, ip, ""); err != nil {
			res.SSHError = err.Error()
			return res, nil
		}
		res.SSH = "password_installed"
	default:
		res.SSHError = err.Error()
		return res, nil
	}
	defer r.Close()
	res.Hostname, _ = r.Run(cctx, "hostname", nil)
	res.Hostname = strings.TrimSpace(res.Hostname)
	res.OS, _ = r.Run(cctx, ". /etc/os-release; echo $PRETTY_NAME", nil)
	res.OS = strings.TrimSpace(res.OS)
	if out, _ := r.Run(cctx, "curl -s -m 8 -o /dev/null -w '%{http_code}' https://deb.nodesource.com/ || true", nil); strings.TrimSpace(out) != "" && strings.TrimSpace(out) != "000" {
		res.Internet = true
	}
	if out, _ := r.Run(cctx, "ls /dev/serial/by-id/ 2>/dev/null | sed 's#^#/dev/serial/by-id/#'; ls /dev/ttyAML* 2>/dev/null", nil); out != "" {
		for _, l := range strings.Split(strings.TrimSpace(out), "\n") {
			if l = strings.TrimSpace(l); l != "" {
				res.SerialPorts = append(res.SerialPorts, l)
			}
		}
	}
	if out, _ := r.Run(cctx, "systemctl list-units --type=service --state=running --no-legend 2>/dev/null | awk '{print $1}' | grep -E 'mosquitto|zigbee|modbus|bridge|relay' || true", nil); out != "" {
		for _, l := range strings.Fields(out) {
			res.Installed = append(res.Installed, l)
		}
	}
	return res, nil
}

// ---------------------------------------------------------------- replacement job

type ReplaceRequest struct {
	IP        string            `json:"ip"`
	Backup    string            `json:"backup"`     // backup set dir
	Zigbee    bool              `json:"zigbee"`     // install Zigbee2MQTT and restore its network/devices
	Flash     bool              `json:"flash"`      // check the Zigbee dongle firmware and update an old EmberZNet
	Apps      []string          `json:"apps"`       // "opt/<app>" to restore (bridges)
	PortMap   map[string]string `json:"port_map"`   // old serial path -> new
	SwitchURL bool              `json:"switch_url"` // point the SCADA controller to the new IP at the end
}

type ReplaceStep struct {
	Name   string `json:"name"`
	Status string `json:"status"` // wait | run | ok | skip | fail
	Note   string `json:"note,omitempty"`
}

type ReplaceJob struct {
	ID       string        `json:"id"`
	IP       string        `json:"ip"`
	Started  time.Time     `json:"started"`
	Finished *time.Time    `json:"finished,omitempty"`
	Running  bool          `json:"running"`
	OK       bool          `json:"ok"`
	Error    string        `json:"error,omitempty"`
	Steps    []ReplaceStep `json:"steps"`
	Log      []string      `json:"log"`
	mu       sync.Mutex
}

func (j *ReplaceJob) logf(format string, a ...any) {
	j.mu.Lock()
	defer j.mu.Unlock()
	for _, l := range strings.Split(strings.TrimRight(fmt.Sprintf(format, a...), "\n"), "\n") {
		j.Log = append(j.Log, time.Now().Format("15:04:05")+"  "+l)
	}
	if len(j.Log) > 1500 {
		j.Log = j.Log[len(j.Log)-1500:]
	}
}

func (j *ReplaceJob) step(i int, status, note string) {
	j.mu.Lock()
	j.Steps[i].Status, j.Steps[i].Note = status, note
	j.mu.Unlock()
}

// Write lets remote command output stream into the job log.
func (j *ReplaceJob) Write(p []byte) (int, error) {
	for _, l := range strings.Split(strings.TrimRight(string(p), "\n"), "\n") {
		if l = strings.TrimRight(l, "\r"); strings.TrimSpace(l) != "" {
			j.logf("    %s", l)
		}
	}
	return len(p), nil
}

// ReplaceView: a copy of the job state for the API (no lock inside).
type ReplaceView struct {
	ID       string        `json:"id"`
	IP       string        `json:"ip"`
	Started  time.Time     `json:"started"`
	Finished *time.Time    `json:"finished,omitempty"`
	Running  bool          `json:"running"`
	OK       bool          `json:"ok"`
	Error    string        `json:"error,omitempty"`
	Steps    []ReplaceStep `json:"steps"`
	Log      []string      `json:"log"`
}

func (j *ReplaceJob) Snapshot() ReplaceView {
	j.mu.Lock()
	defer j.mu.Unlock()
	cp := ReplaceView{ID: j.ID, IP: j.IP, Started: j.Started, Finished: j.Finished, Running: j.Running, OK: j.OK, Error: j.Error,
		Steps: append([]ReplaceStep{}, j.Steps...), Log: append([]string{}, j.Log...)}
	return cp
}

var (
	jobsMu sync.Mutex
	jobs   = map[string]*ReplaceJob{}
)

func (c *Controllers) ReplaceJob(id string) *ReplaceJob {
	jobsMu.Lock()
	defer jobsMu.Unlock()
	return jobs[id]
}

// StartReplace validates the request and runs the rebuild in the background.
func (c *Controllers) StartReplace(ctx context.Context, a Actor, b *CtrlBackups, id string, req ReplaceRequest) (*ReplaceJob, error) {
	rec, ok := c.find(ctx, id)
	if !ok {
		return nil, ErrUnknownNode
	}
	if net.ParseIP(req.IP) == nil {
		return nil, fmt.Errorf("%w: IP-адрес нового контроллера", ErrBadRequest)
	}
	switch rec.Type {
	case "ha":
		return c.startReplaceHA(ctx, a, b, rec, req)
	case "jethub_mqtt":
	default:
		return nil, fmt.Errorf("%w: замена не поддерживается для типа %s", ErrBadRequest, rec.Type)
	}
	var set *BackupSet
	for _, s := range b.Backups(id) {
		if s.Dir == req.Backup {
			s := s
			set = &s
		}
	}
	if set == nil {
		return nil, fmt.Errorf("%w: копия %q не найдена", ErrBadRequest, req.Backup)
	}
	for _, app := range req.Apps {
		if !contains(set.Apps, app) {
			return nil, fmt.Errorf("%w: в копии нет %s", ErrBadRequest, app)
		}
	}
	if req.Zigbee && !set.HasZ2M {
		return nil, fmt.Errorf("%w: в копии нет данных Zigbee2MQTT", ErrBadRequest)
	}
	jobsMu.Lock()
	if j := jobs[id]; j != nil && j.Snapshot().Running {
		jobsMu.Unlock()
		return nil, errors.New("замена уже выполняется")
	}
	names := []string{"Подключение по SSH", "Проверка системы", "Пакеты (Mosquitto, Python)", "Файлы из бэкапа",
		"Приложения (мосты)", "Zigbee2MQTT", "Прошивка Zigbee-донгла", "Запуск служб", "Переключение SCADA на новый адрес"}
	j := &ReplaceJob{ID: id, IP: req.IP, Started: time.Now(), Running: true}
	for _, n := range names {
		j.Steps = append(j.Steps, ReplaceStep{Name: n, Status: "wait"})
	}
	jobs[id] = j
	jobsMu.Unlock()

	c.hub.Journal(ctx, store.JournalEntry{Level: "warning", Category: "config", Username: a.User, Source: a.Source,
		Message: fmt.Sprintf("Замена контроллера «%s»: новый %s, копия %s, Zigbee: %v, мосты: %s", rec.Title, req.IP, req.Backup, req.Zigbee, strings.Join(req.Apps, ", "))})
	go c.runReplace(a, b, rec, *set, req, j)
	return j, nil
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

func (c *Controllers) runReplace(a Actor, b *CtrlBackups, rec store.Controller, set BackupSet, req ReplaceRequest, j *ReplaceJob) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Minute)
	defer cancel()
	fail := func(i int, err error) {
		j.step(i, "fail", err.Error())
		j.logf("ОШИБКА: %v", err)
		now := time.Now()
		j.mu.Lock()
		j.Running, j.Error, j.Finished = false, err.Error(), &now
		j.mu.Unlock()
		c.hub.Journal(ctx, store.JournalEntry{Level: "error", Category: "config", Username: a.User, Source: a.Source,
			Message: fmt.Sprintf("Замена контроллера «%s» прервана: %v", rec.Title, err)})
	}
	run := func(r *Remote, cmd string) error {
		out, err := r.Run(ctx, cmd, j)
		if err != nil {
			tail := strings.TrimSpace(out)
			if len(tail) > 300 {
				tail = tail[len(tail)-300:]
			}
			return fmt.Errorf("%v: %s", err, tail)
		}
		return nil
	}

	// 0 — SSH
	j.step(0, "run", "")
	r, err := c.Dial(ctx, req.IP, "")
	if err != nil {
		fail(0, err)
		return
	}
	defer r.Close()
	j.step(0, "ok", "ключ SCADA")

	// 1 — system
	j.step(1, "run", "")
	osName, _ := r.Run(ctx, ". /etc/os-release; echo $PRETTY_NAME; uname -m", nil)
	j.logf("Система: %s", strings.ReplaceAll(strings.TrimSpace(osName), "\n", ", "))
	if out, _ := r.Run(ctx, "command -v apt-get >/dev/null && echo apt", nil); strings.TrimSpace(out) != "apt" {
		fail(1, errors.New("на контроллере нет apt (ожидается Armbian/Debian JetHome)"))
		return
	}
	if out, _ := r.Run(ctx, "curl -s -m 10 -o /dev/null -w '%{http_code}' https://deb.debian.org/ || true", nil); strings.TrimSpace(out) == "000" || strings.TrimSpace(out) == "" {
		fail(1, errors.New("у контроллера нет доступа в интернет — пакеты не установить"))
		return
	}
	j.step(1, "ok", strings.SplitN(strings.TrimSpace(osName), "\n", 2)[0])

	// 2 — base packages
	j.step(2, "run", "")
	if err := run(r, "export DEBIAN_FRONTEND=noninteractive; apt-get update -qq && apt-get install -y -qq mosquitto mosquitto-clients "+
		"python3-venv python3-pip python3-paho-mqtt python3-serial git curl ca-certificates unzip >/tmp/scada-apt.log 2>&1 || (tail -20 /tmp/scada-apt.log; exit 1)"); err != nil {
		fail(2, err)
		return
	}
	j.step(2, "ok", "")

	// 3 — files from the backup
	j.step(3, "run", "")
	dir := filepath.Join(b.backupDir(rec.ID), set.Dir)
	members := []string{}
	if set.HasFiles {
		tgz, err := os.ReadFile(filepath.Join(dir, "jethub_files.tar.gz"))
		if err != nil {
			fail(3, err)
			return
		}
		if err := r.Upload(ctx, tgz, "/tmp/scada-restore.tgz", "600"); err != nil {
			fail(3, err)
			return
		}
		members = append(members, "etc/mosquitto")
		members = append(members, req.Apps...)
		for _, u := range set.Units {
			members = append(members, "etc/systemd/system/"+u)
		}
		if req.Zigbee {
			members = append(members, "opt/zigbee2mqtt/data")
		}
		if err := run(r, "tar xzf /tmp/scada-restore.tgz -C / --wildcards "+quoteAll(members)+" 2>&1 | grep -v 'Not found in archive' || true"); err != nil {
			fail(3, err)
			return
		}
		j.logf("Распакованы: %s", strings.Join(members, ", "))
	} else {
		j.logf("В копии нет файлов контроллера (не было SSH-доступа при бэкапе) — восстанавливается только Zigbee2MQTT")
	}
	if req.Zigbee && !contains(members, "opt/zigbee2mqtt/data") {
		zip, err := os.ReadFile(filepath.Join(dir, "zigbee2mqtt_data.zip"))
		if err != nil {
			fail(3, fmt.Errorf("нет архива Zigbee2MQTT: %w", err))
			return
		}
		if err := r.Upload(ctx, zip, "/tmp/scada-z2m.zip", "600"); err != nil {
			fail(3, err)
			return
		}
		if err := run(r, "mkdir -p /opt/zigbee2mqtt/data && unzip -o -q /tmp/scada-z2m.zip -d /opt/zigbee2mqtt/data"); err != nil {
			fail(3, err)
			return
		}
	}
	// serial ports of the new device
	for from, to := range req.PortMap {
		if from == "" || to == "" || from == to || !portRe.MatchString(from) || !portRe.MatchString(to) {
			continue
		}
		targets := quoteAll(append(append([]string{}, req.Apps...), "opt/zigbee2mqtt/data/configuration.yaml"))
		if err := run(r, "cd / && grep -rlF "+shellQuote(from)+" "+targets+" 2>/dev/null | xargs -r sed -i 's#"+from+"#"+to+"#g'"); err != nil {
			fail(3, err)
			return
		}
		j.logf("Порт %s → %s", from, to)
	}
	j.step(3, "ok", fmt.Sprintf("копия %s", set.Dir))

	// 4 — python apps (venvs from requirements)
	j.step(4, "run", "")
	if len(req.Apps) == 0 {
		j.step(4, "skip", "не выбраны")
	} else {
		for _, app := range req.Apps {
			p := "/" + app
			if err := run(r, "cd "+shellQuote(p)+" && if [ -f requirements.freeze.txt ]; then python3 -m venv venv && venv/bin/pip install -q -r requirements.freeze.txt; else echo 'без виртуального окружения'; fi"); err != nil {
				fail(4, fmt.Errorf("%s: %w", app, err))
				return
			}
			j.logf("Приложение %s готово", app)
		}
		j.step(4, "ok", strings.Join(req.Apps, ", "))
	}

	// 5 — Zigbee2MQTT
	j.step(5, "run", "")
	if !req.Zigbee {
		j.step(5, "skip", "не выбран")
	} else {
		script := `set -e
export DEBIAN_FRONTEND=noninteractive
if ! node -v 2>/dev/null | grep -qE '^v(2[0-9])'; then
  curl -fsSL https://deb.nodesource.com/setup_22.x -o /tmp/ns.sh && bash /tmp/ns.sh >/tmp/ns.log 2>&1 && apt-get install -y -qq nodejs >/dev/null
fi
node -v
id zigbee2mqtt >/dev/null 2>&1 || useradd -r -M -d /opt/zigbee2mqtt -s /usr/sbin/nologin -G dialout zigbee2mqtt
cd /opt
if [ ! -f zigbee2mqtt/package.json ]; then
  mkdir -p /tmp/z2m-data && cp -a zigbee2mqtt/data/. /tmp/z2m-data/ 2>/dev/null || true
  rm -rf zigbee2mqtt.new && git clone -q --depth 1 https://github.com/Koenkk/zigbee2mqtt.git zigbee2mqtt.new
  mkdir -p zigbee2mqtt.new/data && cp -a /tmp/z2m-data/. zigbee2mqtt.new/data/ 2>/dev/null || true
  rm -rf zigbee2mqtt && mv zigbee2mqtt.new zigbee2mqtt
fi
cd /opt/zigbee2mqtt
corepack enable >/dev/null 2>&1 || true
COREPACK_ENABLE_DOWNLOAD_PROMPT=0 corepack prepare pnpm@latest --activate >/dev/null 2>&1 || true
echo "Установка зависимостей Zigbee2MQTT (несколько минут)…"
COREPACK_ENABLE_DOWNLOAD_PROMPT=0 pnpm install --frozen-lockfile >/tmp/z2m-install.log 2>&1 || (tail -20 /tmp/z2m-install.log; exit 1)
COREPACK_ENABLE_DOWNLOAD_PROMPT=0 pnpm run build >/tmp/z2m-build.log 2>&1 || (tail -20 /tmp/z2m-build.log; exit 1)
chown -R zigbee2mqtt:zigbee2mqtt /opt/zigbee2mqtt
if [ ! -f /etc/systemd/system/zigbee2mqtt.service ]; then
cat > /etc/systemd/system/zigbee2mqtt.service <<UNIT
[Unit]
Description=Zigbee2MQTT
After=network-online.target mosquitto.service
Wants=network-online.target

[Service]
User=zigbee2mqtt
WorkingDirectory=/opt/zigbee2mqtt
Environment=NODE_ENV=production
ExecStart=/usr/bin/node index.js
Restart=always
RestartSec=10

[Install]
WantedBy=multi-user.target
UNIT
fi
grep -E '^\s*(port|adapter):' /opt/zigbee2mqtt/data/configuration.yaml || true
echo "Zigbee2MQTT $(node -p 'require(\"./package.json\").version')"
`
		if err := run(r, script); err != nil {
			fail(5, err)
			return
		}
		j.step(5, "ok", "")
	}

	// 6 — dongle firmware (EmberZNet older than 7.4 is not supported by Zigbee2MQTT 2.x)
	j.step(6, "run", "")
	if !req.Zigbee || !req.Flash {
		j.step(6, "skip", "не выбрано")
	} else {
		script := `set -e
PORT=$(grep -E '^\s*port:\s*/dev' /opt/zigbee2mqtt/data/configuration.yaml | head -1 | awk '{print $2}')
echo "Порт донгла: $PORT"
case "$PORT" in *Sonoff*|*SONOFF*|*ITead*) ;; *) echo "Не USB-донгл Sonoff — прошивка не проверяется"; exit 0;; esac
systemctl stop zigbee2mqtt 2>/dev/null || true
[ -x /opt/flasher/bin/universal-silabs-flasher ] || (python3 -m venv /opt/flasher && /opt/flasher/bin/pip install -q universal-silabs-flasher)
V=$(timeout 90 /opt/flasher/bin/universal-silabs-flasher --device "$PORT" probe 2>&1 | grep -o "version '[0-9.]*" | head -1 | tr -d "'" | awk '{print $2}')
echo "Прошивка донгла: ${V:-не определена}"
MAJ=$(echo "$V" | cut -d. -f1); MIN=$(echo "$V" | cut -d. -f2)
if [ -n "$V" ] && { [ "$MAJ" -gt 7 ] || { [ "$MAJ" -eq 7 ] && [ "$MIN" -ge 4 ]; }; }; then echo "Обновление не требуется"; exit 0; fi
if [ -z "$V" ]; then echo "Прошивка не определена (не EmberZNet?) — пропуск"; exit 0; fi
cd /opt/flasher
F=zbdonglee_zigbee_ncp_8.0.3.0_sw_flow_115200.gbl
[ -f $F ] || curl -fsSL -o $F https://github.com/darkxst/silabs-firmware-builder/releases/download/20250627/$F
timeout 300 /opt/flasher/bin/universal-silabs-flasher --device "$PORT" flash --firmware $F 2>&1 | grep -v "%|" | tail -5
timeout 90 /opt/flasher/bin/universal-silabs-flasher --device "$PORT" probe 2>&1 | grep -i detected
`
		if err := run(r, script); err != nil {
			fail(6, err)
			return
		}
		j.step(6, "ok", "")
	}

	// 7 — services
	j.step(7, "run", "")
	units := []string{"mosquitto"}
	for _, u := range set.Units {
		name := strings.TrimSuffix(u, ".service")
		if name == "zigbee2mqtt" {
			continue
		}
		if unitBelongs(dir, u, req.Apps) {
			units = append(units, name)
		}
	}
	if req.Zigbee {
		units = append(units, "zigbee2mqtt")
	}
	if err := run(r, "systemctl daemon-reload && for u in "+strings.Join(units, " ")+"; do systemctl enable -q \"$u\" && systemctl restart \"$u\"; done; sleep 20; "+
		"for u in "+strings.Join(units, " ")+"; do echo \"$u: $(systemctl is-active $u)\"; done"); err != nil {
		fail(7, err)
		return
	}
	if out, _ := r.Run(ctx, "for u in "+strings.Join(units, " ")+"; do systemctl is-active -q $u || echo $u; done", nil); strings.TrimSpace(out) != "" {
		fail(7, fmt.Errorf("не запустились: %s (журнал: journalctl -u <служба>)", strings.Join(strings.Fields(out), ", ")))
		return
	}
	j.step(7, "ok", strings.Join(units, ", "))

	// 8 — point SCADA to the new controller
	j.step(8, "run", "")
	if !req.SwitchURL {
		j.step(8, "skip", "адрес в SCADA не меняли")
	} else {
		newURL := strings.Replace(rec.URL, hostOf(rec.URL), req.IP, 1)
		if _, err := c.Save(ctx, a, ControllerSpec{ID: rec.ID, Title: rec.Title, URL: newURL, Username: rec.Username, Bridge: rec.Bridge, Enabled: true}); err != nil {
			fail(8, err)
			return
		}
		online := false
		for i := 0; i < 20 && !online; i++ {
			time.Sleep(3 * time.Second)
			on, _ := c.hub.DriverStatus()
			online = on[rec.ID]
		}
		if !online {
			fail(8, fmt.Errorf("SCADA переключена на %s, но связи нет — проверьте Mosquitto и логин MQTT", newURL))
			return
		}
		j.step(8, "ok", newURL)
	}
	now := time.Now()
	j.mu.Lock()
	j.Running, j.OK, j.Finished = false, true, &now
	j.mu.Unlock()
	j.logf("Готово. Проверьте приборы контроллера в SCADA; Zigbee-устройства переподключаются в течение нескольких минут.")
	c.hub.Journal(ctx, store.JournalEntry{Level: "warning", Category: "config", Username: a.User, Source: a.Source,
		Message: fmt.Sprintf("Контроллер «%s» заменён: %s (копия %s)", rec.Title, req.IP, set.Dir)})
}

// unitBelongs: a systemd unit from the backup is started only if it runs one of the chosen apps.
func unitBelongs(dir, unit string, apps []string) bool {
	tgz, err := os.ReadFile(filepath.Join(dir, "jethub_files.tar.gz"))
	if err != nil {
		return false
	}
	zr, err := gzip.NewReader(bytes.NewReader(tgz))
	if err != nil {
		return false
	}
	tr := tar.NewReader(zr)
	for {
		h, err := tr.Next()
		if err != nil {
			return false
		}
		if strings.TrimPrefix(h.Name, "./") == "etc/systemd/system/"+unit {
			b, _ := io.ReadAll(tr)
			for _, a := range apps {
				if strings.Contains(string(b), "/"+a) {
					return true
				}
			}
			return false
		}
	}
}

func quoteAll(l []string) string {
	q := make([]string, len(l))
	for i, s := range l {
		q[i] = shellQuote(s)
	}
	return strings.Join(q, " ")
}
