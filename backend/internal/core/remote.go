package core

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
)

// SSH access of SCADA to JetHub controllers (backups of files, replacement of a failed controller).
// SCADA has its own ed25519 key (private part encrypted in the DB). A root password is used only once
// to install the public key and is never stored.

const sshKeySetting = "ssh:key" // sealed PEM

var sshKeyMu sync.Mutex

// SSHSigner returns SCADA's key, generating it on first use.
func (c *Controllers) SSHSigner(ctx context.Context) (ssh.Signer, error) {
	sshKeyMu.Lock()
	defer sshKeyMu.Unlock()
	var sealed string
	if ok, _ := c.hub.Store.GetSetting(ctx, sshKeySetting, &sealed); ok && sealed != "" {
		pemText, err := c.box.Open(sealed)
		if err != nil {
			return nil, err
		}
		return ssh.ParsePrivateKey([]byte(pemText))
	}
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	block, err := ssh.MarshalPrivateKey(priv, "robstor-scada")
	if err != nil {
		return nil, err
	}
	pemText := string(pem.EncodeToMemory(block))
	if sealed, err = c.box.Seal(pemText); err != nil {
		return nil, err
	}
	if err := c.hub.Store.SetSetting(ctx, sshKeySetting, sealed, "system"); err != nil {
		return nil, err
	}
	c.log.Info("SCADA SSH key generated")
	return ssh.ParsePrivateKey([]byte(pemText))
}

// SSHPublicKey: the line to put into authorized_keys.
func (c *Controllers) SSHPublicKey(ctx context.Context) (string, error) {
	s, err := c.SSHSigner(ctx)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(s.PublicKey()))) + " robstor-scada", nil
}

// Remote is one SSH session target.
type Remote struct {
	Host   string
	client *ssh.Client
}

// hostOf: "tcp://172.16.55.116:1883" -> "172.16.55.116"
func hostOf(u string) string {
	if p, err := url.Parse(u); err == nil && p.Hostname() != "" {
		return p.Hostname()
	}
	h := strings.TrimPrefix(strings.TrimPrefix(u, "tcp://"), "http://")
	if i := strings.IndexAny(h, ":/"); i > 0 {
		h = h[:i]
	}
	return h
}

// Dial connects with SCADA's key, or — when password != "" — with the password (to install the key).
// Host keys: a replaced controller has a new key by definition, so they are not pinned (LAN only).
func (c *Controllers) Dial(ctx context.Context, host, password string) (*Remote, error) {
	var auth []ssh.AuthMethod
	if password != "" {
		auth = append(auth, ssh.Password(password), ssh.KeyboardInteractive(func(_, _ string, qs []string, _ []bool) ([]string, error) {
			a := make([]string, len(qs))
			for i := range qs {
				a[i] = password
			}
			return a, nil
		}))
	} else {
		s, err := c.SSHSigner(ctx)
		if err != nil {
			return nil, err
		}
		auth = append(auth, ssh.PublicKeys(s))
	}
	cfg := &ssh.ClientConfig{User: "root", Auth: auth, HostKeyCallback: ssh.InsecureIgnoreHostKey(), Timeout: 10 * time.Second}
	d := net.Dialer{Timeout: 10 * time.Second}
	conn, err := d.DialContext(ctx, "tcp", net.JoinHostPort(host, "22"))
	if err != nil {
		return nil, fmt.Errorf("SSH %s: %w", host, err)
	}
	cc, chans, reqs, err := ssh.NewClientConn(conn, host, cfg)
	if err != nil {
		conn.Close()
		if strings.Contains(err.Error(), "unable to authenticate") {
			if password != "" {
				return nil, fmt.Errorf("SSH %s: неверный пароль root", host)
			}
			return nil, ErrNoSSHKey
		}
		return nil, fmt.Errorf("SSH %s: %w", host, err)
	}
	return &Remote{Host: host, client: ssh.NewClient(cc, chans, reqs)}, nil
}

var ErrNoSSHKey = errors.New("ключ SCADA не установлен на контроллере — нужен пароль root")

func (r *Remote) Close() { r.client.Close() }

// Run executes a shell command; stdout+stderr are returned (and streamed to out if not nil).
func (r *Remote) Run(ctx context.Context, cmd string, out io.Writer) (string, error) {
	s, err := r.client.NewSession()
	if err != nil {
		return "", err
	}
	defer s.Close()
	var buf bytes.Buffer
	w := io.Writer(&buf)
	if out != nil {
		w = io.MultiWriter(&buf, out)
	}
	s.Stdout, s.Stderr = w, w
	done := make(chan error, 1)
	go func() { done <- s.Run(cmd) }()
	select {
	case <-ctx.Done():
		_ = s.Signal(ssh.SIGKILL)
		return buf.String(), ctx.Err()
	case err := <-done:
		return buf.String(), err
	}
}

// Output runs a command and returns raw stdout (binary safe, e.g. a tar archive).
func (r *Remote) Output(ctx context.Context, cmd string) ([]byte, error) {
	s, err := r.client.NewSession()
	if err != nil {
		return nil, err
	}
	defer s.Close()
	var out, errb bytes.Buffer
	s.Stdout, s.Stderr = &out, &errb
	done := make(chan error, 1)
	go func() { done <- s.Run(cmd) }()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case err := <-done:
		if err != nil {
			return out.Bytes(), fmt.Errorf("%v: %s", err, strings.TrimSpace(errb.String()))
		}
		return out.Bytes(), nil
	}
}

// Upload writes data to a remote file (via stdin, no scp needed).
func (r *Remote) Upload(ctx context.Context, data []byte, path, mode string) error {
	s, err := r.client.NewSession()
	if err != nil {
		return err
	}
	defer s.Close()
	s.Stdin = bytes.NewReader(data)
	var errb bytes.Buffer
	s.Stderr = &errb
	q := shellQuote(path)
	if err := s.Run("mkdir -p \"$(dirname " + q + ")\" && cat > " + q + " && chmod " + mode + " " + q); err != nil {
		return fmt.Errorf("upload %s: %v %s", path, err, errb.String())
	}
	return nil
}

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'"'"'`) + "'" }

// InstallKey: with the root password, add SCADA's public key to authorized_keys.
func (c *Controllers) InstallKey(ctx context.Context, host, password string) error {
	pub, err := c.SSHPublicKey(ctx)
	if err != nil {
		return err
	}
	r, err := c.Dial(ctx, host, password)
	if err != nil {
		return err
	}
	defer r.Close()
	_, err = r.Run(ctx, "mkdir -p /root/.ssh && chmod 700 /root/.ssh && touch /root/.ssh/authorized_keys && "+
		"grep -qF "+shellQuote(pub)+" /root/.ssh/authorized_keys || echo "+shellQuote(pub)+" >> /root/.ssh/authorized_keys; chmod 600 /root/.ssh/authorized_keys", nil)
	return err
}

// SSHStatus: does SCADA's key work on this controller?
func (c *Controllers) SSHStatus(ctx context.Context, id string) (host string, ok bool, err error) {
	rec, found := c.find(ctx, id)
	if !found {
		return "", false, ErrUnknownNode
	}
	host = hostOf(rec.URL)
	cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	r, err := c.Dial(cctx, host, "")
	if err != nil {
		return host, false, err
	}
	r.Close()
	return host, true, nil
}
