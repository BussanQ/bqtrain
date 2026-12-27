package hostenv

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"strings"
)

func SealCredential(key *rsa.PublicKey, value string) (string, error) {
	raw := make([]byte, 32)
	rand.Read(raw)
	defer clear(raw)
	encrypted, err := rsa.EncryptOAEP(sha256.New(), rand.Reader, key, raw, nil)
	if err != nil {
		return "", err
	}
	a, err := aes.NewCipher(raw)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(a)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	rand.Read(nonce)
	ciphertext := gcm.Seal(nil, nonce, []byte(value), []byte("bqtrain-provider-key-v1"))
	enc := base64.StdEncoding.EncodeToString
	return strings.Join([]string{"v1", enc(encrypted), enc(nonce), enc(ciphertext)}, "."), nil
}
