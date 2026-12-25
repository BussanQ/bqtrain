package studio

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"strings"
)

// EncryptCredential implements Studio's v1 provider credential envelope with
// the standard library. Key material is scoped to this call.
func (c *Client) EncryptCredential(ctx context.Context, value string) (string, error) {
	var resp struct {
		Key string `json:"public_key"`
	}
	if err := c.Get(ctx, "/api/providers/public-key", &resp); err != nil {
		return "", err
	}
	block, _ := pem.Decode([]byte(resp.Key))
	if block == nil {
		return "", errors.New("Studio 未提供有效公钥")
	}
	parsed, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		return "", err
	}
	key, ok := parsed.(*rsa.PublicKey)
	if !ok || key.Size() < 256 {
		return "", errors.New("不支持此 Studio 公钥")
	}
	return SealCredential(key, value)
}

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
	ciphertext := gcm.Seal(nil, nonce, []byte(value), []byte("unsloth-studio-provider-key-v1"))
	enc := base64.StdEncoding.EncodeToString
	return strings.Join([]string{"v1", enc(encrypted), enc(nonce), enc(ciphertext)}, "."), nil
}
