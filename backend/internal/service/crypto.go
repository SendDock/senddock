package service

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"strings"
)

const ciphertextVersionPrefix = "v1:"

var (
	ErrEmptyKeyring      = errors.New("at least one encryption key is required")
	ErrKeyTooShort       = errors.New("encryption key must be at least 32 characters")
	ErrDecryptionFailed  = errors.New("could not decrypt ciphertext with any configured key")
)

type keyEntry struct {
	id  string
	key []byte
}

type Keyring struct {
	entries []keyEntry
}

func deriveKey(secret string) []byte {
	hash := sha256.Sum256([]byte(secret))
	return hash[:]
}

func keyFingerprint(key []byte) string {
	sum := sha256.Sum256(key)
	return hex.EncodeToString(sum[:4])
}

func ParseEncryptionKeys(encryptionKeysEnv, encryptionKeyEnv, jwtSecret string) ([]string, bool) {
	raw := strings.TrimSpace(encryptionKeysEnv)
	if raw != "" {
		var keys []string
		for _, part := range strings.Split(raw, ",") {
			part = strings.TrimSpace(part)
			if part != "" {
				keys = append(keys, part)
			}
		}
		if len(keys) > 0 {
			return keys, false
		}
	}
	if single := strings.TrimSpace(encryptionKeyEnv); single != "" {
		return []string{single}, false
	}
	if jwtSecret != "" {
		return []string{jwtSecret}, true
	}
	return nil, true
}

func NewKeyring(rawKeys []string) (*Keyring, error) {
	return newKeyring(rawKeys, true)
}

func NewKeyringUnchecked(rawKeys []string) (*Keyring, error) {
	return newKeyring(rawKeys, false)
}

func newKeyring(rawKeys []string, enforceMinLen bool) (*Keyring, error) {
	if len(rawKeys) == 0 {
		return nil, ErrEmptyKeyring
	}
	entries := make([]keyEntry, 0, len(rawKeys))
	seen := make(map[string]bool, len(rawKeys))
	for _, raw := range rawKeys {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		id := ""
		secret := raw
		if idx := strings.IndexByte(raw, ':'); idx > 0 && idx < len(raw)-1 {
			prefix := strings.TrimSpace(raw[:idx])
			rest := strings.TrimSpace(raw[idx+1:])
			if prefix != "" && !strings.ContainsAny(prefix, " \t\r\n") && len(rest) >= 16 {
				id = prefix
				secret = rest
			}
		}
		if enforceMinLen && len(secret) < 32 {
			return nil, ErrKeyTooShort
		}
		derived := deriveKey(secret)
		if id == "" {
			id = keyFingerprint(derived)
		}
		if seen[id] {
			continue
		}
		seen[id] = true
		entries = append(entries, keyEntry{id: id, key: derived})
	}
	if len(entries) == 0 {
		return nil, ErrEmptyKeyring
	}
	return &Keyring{entries: entries}, nil
}

func (k *Keyring) PrimaryID() string {
	if k == nil || len(k.entries) == 0 {
		return ""
	}
	return k.entries[0].id
}

func (k *Keyring) Encrypt(plaintext string) (string, error) {
	if k == nil || len(k.entries) == 0 {
		return "", ErrEmptyKeyring
	}
	primary := k.entries[0]
	encoded, err := encryptWithKey(plaintext, primary.key)
	if err != nil {
		return "", err
	}
	return ciphertextVersionPrefix + primary.id + ":" + encoded, nil
}

func (k *Keyring) Decrypt(encoded string) (string, error) {
	plaintext, _, err := k.DecryptWithStatus(encoded)
	return plaintext, err
}

func (k *Keyring) DecryptWithStatus(encoded string) (string, bool, error) {
	if k == nil || len(k.entries) == 0 {
		return "", false, ErrEmptyKeyring
	}

	if strings.HasPrefix(encoded, ciphertextVersionPrefix) {
		rest := strings.TrimPrefix(encoded, ciphertextVersionPrefix)
		idx := strings.IndexByte(rest, ':')
		if idx <= 0 || idx >= len(rest)-1 {
			return "", false, ErrDecryptionFailed
		}
		id := rest[:idx]
		payload := rest[idx+1:]

		for _, e := range k.entries {
			if e.id == id {
				pt, err := decryptWithKey(payload, e.key)
				if err == nil {
					return pt, e.id != k.entries[0].id, nil
				}
				break
			}
		}
		for _, e := range k.entries {
			if e.id == id {
				continue
			}
			pt, err := decryptWithKey(payload, e.key)
			if err == nil {
				return pt, true, nil
			}
		}
		return "", false, ErrDecryptionFailed
	}

	for _, e := range k.entries {
		pt, err := decryptWithKey(encoded, e.key)
		if err == nil {
			return pt, true, nil
		}
	}
	return "", false, ErrDecryptionFailed
}

func encryptWithKey(plaintext string, key []byte) (string, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}

	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}

	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", err
	}

	ciphertext := gcm.Seal(nonce, nonce, []byte(plaintext), nil)
	return base64.StdEncoding.EncodeToString(ciphertext), nil
}

func decryptWithKey(encoded string, key []byte) (string, error) {
	data, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return "", err
	}

	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}

	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}

	nonceSize := gcm.NonceSize()
	if len(data) < nonceSize {
		return "", errors.New("ciphertext too short")
	}

	nonce, ciphertext := data[:nonceSize], data[nonceSize:]
	plaintext, err := gcm.Open(nil, nonce, ciphertext, nil)
	if err != nil {
		return "", err
	}

	return string(plaintext), nil
}

func Encrypt(plaintext, secret string) (string, error) {
	return encryptWithKey(plaintext, deriveKey(secret))
}

func Decrypt(encoded, secret string) (string, error) {
	kr, err := NewKeyringUnchecked([]string{secret})
	if err != nil {
		return "", err
	}
	return kr.Decrypt(encoded)
}
