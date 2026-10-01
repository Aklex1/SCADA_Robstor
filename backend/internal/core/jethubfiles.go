package core

import (
	"context"
	"errors"
	"time"
)

// Files of a JetHub that are needed to rebuild it (taken over SSH by the controller backup):
// broker config, all apps in /opt (without venvs/node code; with pip freeze), systemd units, Zigbee2MQTT data.
const jethubBackupScript = `set -e
cd /
for v in /opt/*/venv; do [ -x "$v/bin/pip" ] && "$v/bin/pip" freeze > "$(dirname "$v")/requirements.freeze.txt" 2>/dev/null || true; done
apps=""
for d in /opt/*; do
  [ -d "$d" ] || continue
  case "$(basename "$d")" in zigbee2mqtt|flasher|containerd|*venv*) continue;; esac
  apps="$apps ${d#/}"
done
units=""
for u in /etc/systemd/system/*.service; do [ -f "$u" ] && [ ! -L "$u" ] && units="$units ${u#/}"; done
extra=""
[ -d /opt/zigbee2mqtt/data ] && extra="opt/zigbee2mqtt/data"
tar czf - --exclude='*/venv' --exclude='*venv*' --exclude='*.example.*' --exclude='*/node_modules' --exclude='*.log' --exclude='*/log' --exclude='*/__pycache__' \
  etc/mosquitto $apps $units $extra 2>/dev/null
`

const jethubManifestScript = `set +e
echo "{"
echo "\"hostname\": \"$(hostname)\","
echo "\"os\": \"$(. /etc/os-release; echo $PRETTY_NAME)\","
echo "\"kernel\": \"$(uname -r)\","
echo "\"ip\": \"$(ip -4 -br addr show eth0 2>/dev/null | awk '{print $3}')\","
echo "\"mac_eth0\": \"$(cat /sys/class/net/eth0/address 2>/dev/null)\","
echo "\"node\": \"$(node -v 2>/dev/null)\","
echo "\"zigbee2mqtt\": \"$(node -p 'require(\"/opt/zigbee2mqtt/package.json\").version' 2>/dev/null)\","
echo "\"serial_by_id\": \"$(ls /dev/serial/by-id 2>/dev/null | tr '\n' ' ')\","
echo "\"services\": \"$(systemctl list-units --type=service --state=running --no-legend 2>/dev/null | awk '{print $1}' | grep -E 'mosquitto|zigbee|modbus|bridge|relay|mqtt' | tr '\n' ' ')\","
echo "\"apps\": \"$(ls -d /opt/*/ 2>/dev/null | tr '\n' ' ')\""
echo "}"
`

// jethubFiles: tar.gz + manifest over SSH; ErrNoSSHKey when SCADA's key is not installed.
func (c *Controllers) jethubFiles(ctx context.Context, id string) (map[string][]byte, error) {
	rec, ok := c.find(ctx, id)
	if !ok {
		return nil, ErrUnknownNode
	}
	cctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	r, err := c.Dial(cctx, hostOf(rec.URL), "")
	if err != nil {
		return nil, err
	}
	defer r.Close()
	tgz, err := r.Output(cctx, jethubBackupScript)
	if err != nil && len(tgz) == 0 {
		return nil, err
	}
	man, _ := r.Output(cctx, jethubManifestScript)
	return map[string][]byte{"jethub_files.tar.gz": tgz, "jethub_manifest.json": man}, nil
}

var errNotJetHub = errors.New("not a JetHub")

// JetHubFiles is used by the controller backup for jethub_mqtt controllers.
func (c *Controllers) JetHubFiles(ctx context.Context, id string) (map[string][]byte, error) {
	rec, ok := c.find(ctx, id)
	if !ok || rec.Type != "jethub_mqtt" {
		return nil, errNotJetHub
	}
	return c.jethubFiles(ctx, id)
}
