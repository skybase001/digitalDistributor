package delivery

import (
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"encoding/json"
	"errors"
)

type Vault struct {
	Active string
	keys   map[string]cipher.AEAD
}

var invalid = errors.New("invalid delivery key or ciphertext")

func New(active string, keys map[string]string) (*Vault, error) {
	v := &Vault{active, map[string]cipher.AEAD{}}
	for id, encoded := range keys {
		b, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil || len(b) != 32 || id == "" {
			return nil, invalid
		}
		block, err := aes.NewCipher(b)
		if err != nil {
			return nil, invalid
		}
		v.keys[id], err = cipher.NewGCMWithRandomNonce(block)
		if err != nil {
			return nil, err
		}
	}
	if v.keys[active] == nil {
		return nil, invalid
	}
	return v, nil
}
func (v *Vault) Seal(order string, codes []string) []byte {
	b, _ := json.Marshal(codes)
	return v.keys[v.Active].Seal(nil, nil, b, []byte(order))
}
func (v *Vault) Open(order, id string, b []byte) ([]string, error) {
	a := v.keys[id]
	if a == nil {
		return nil, invalid
	}
	decoded, err := a.Open(nil, nil, b, []byte(order))
	var codes []string
	if err != nil || json.Unmarshal(decoded, &codes) != nil || len(codes) == 0 {
		return nil, invalid
	}
	return codes, nil
}
