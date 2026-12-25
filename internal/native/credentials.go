package native

import (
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
	"sync"

	"bqtrain/internal/studio"
)

// The transport key lives for one desktop session. Persistent secrets use
// Studio's separate installation key and authenticated provider scope.
type credentialEnvelope struct {
	once sync.Once
	key  *rsa.PrivateKey
	err  error
}

func (e *credentialEnvelope) private() (*rsa.PrivateKey, error) {
	e.once.Do(func() { e.key, e.err = rsa.GenerateKey(rand.Reader, 2048) })
	return e.key, e.err
}

func (s *Service) EncryptCredential(value string) (string, error) {
	k, err := s.credentials.private()
	if err != nil {
		return "", err
	}
	return studio.SealCredential(&k.PublicKey, value)
}

func (e *credentialEnvelope) public() (M, error) {
	k, err := e.private()
	if err != nil {
		return nil, err
	}
	der, err := x509.MarshalPKIXPublicKey(&k.PublicKey)
	if err != nil {
		return nil, err
	}
	return M{"public_key": string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))}, nil
}

var invalidCredential = errors.New("凭据无效，请重新输入 API 密钥")

func (e *credentialEnvelope) open(value string) (string, error) {
	if len(value) > 32768 {
		return "", invalidCredential
	}
	parts := strings.SplitN(value, ".", 5)
	if len(parts) != 4 || parts[0] != "v1" {
		return "", invalidCredential
	}
	key, err := e.private()
	if err != nil {
		return "", err
	}
	var data [3][]byte
	for i, x := range parts[1:] {
		data[i], err = base64.StdEncoding.DecodeString(x)
		if err != nil {
			return "", invalidCredential
		}
	}
	raw, err := rsa.DecryptOAEP(sha256.New(), rand.Reader, key, data[0], nil)
	if err != nil || len(raw) != 32 {
		return "", invalidCredential
	}
	defer clear(raw)
	block, err := aes.NewCipher(raw)
	if err != nil {
		return "", invalidCredential
	}
	a, err := cipher.NewGCM(block)
	if err != nil || len(data[1]) != a.NonceSize() {
		return "", invalidCredential
	}
	b, err := a.Open(nil, data[1], data[2], []byte("unsloth-studio-provider-key-v1"))
	if err != nil || len(b) == 0 || strings.ContainsAny(string(b), " \t\r\n\x00") {
		return "", invalidCredential
	}
	return string(b), nil
}
