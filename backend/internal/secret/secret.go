// Package secret encrypts controller credentials (HA tokens, MQTT passwords) at rest.
// AES-256-GCM; the key comes from SCADA_SECRET_KEY (64 hex chars) or a key file
// created on first start (keep it out of git and back it up with the database).
package secret

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strings"
)

type Box struct{ aead cipher.AEAD }

// Open returns a Box from a hex key, or loads/creates keyFile when hexKey is empty.
func Open(hexKey, keyFile string) (*Box, bool, error) {
	created := false
	if hexKey == "" {
		if b, err := os.ReadFile(keyFile); err == nil {
			hexKey = strings.TrimSpace(string(b))
		} else if errors.Is(err, os.ErrNotExist) {
			k := make([]byte, 32)
			if _, err := rand.Read(k); err != nil {
				return nil, false, err
			}
			hexKey = hex.EncodeToString(k)
			if err := os.WriteFile(keyFile, []byte(hexKey+"\n"), 0o600); err != nil {
				return nil, false, fmt.Errorf("write key file: %w", err)
			}
			created = true
		} else {
			return nil, false, err
		}
	}
	key, err := hex.DecodeString(hexKey)
	if err != nil || len(key) != 32 {
		return nil, false, fmt.Errorf("secret key must be 64 hex chars")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, false, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, false, err
	}
	return &Box{aead: aead}, created, nil
}

func (b *Box) Seal(plain string) (string, error) {
	if plain == "" {
		return "", nil
	}
	nonce := make([]byte, b.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	return "v1:" + base64.StdEncoding.EncodeToString(b.aead.Seal(nonce, nonce, []byte(plain), nil)), nil
}

func (b *Box) Open(sealed string) (string, error) {
	if sealed == "" {
		return "", nil
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(sealed, "v1:"))
	if err != nil || len(raw) < b.aead.NonceSize() {
		return "", errors.New("secret: bad ciphertext")
	}
	n := b.aead.NonceSize()
	out, err := b.aead.Open(nil, raw[:n], raw[n:], nil)
	if err != nil {
		return "", errors.New("secret: cannot decrypt (wrong key?)")
	}
	return string(out), nil
}

// Mask shows only the edges of a secret.
func Mask(s string) string {
	if len(s) <= 10 {
		return strings.Repeat("•", len(s))
	}
	return s[:4] + "…" + s[len(s)-4:]
}
