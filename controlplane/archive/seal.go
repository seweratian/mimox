package archive

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"

	"golang.org/x/crypto/argon2"
)

const (
	sealMagic    = "MIMOXBK1"
	sealTime     = 2
	sealMemory   = 19 * 1024
	sealThreads  = 1
	saltOffset   = 17
	nonceOffset  = saltOffset + 16
	headerLength = nonceOffset + 12
)

// ErrBadPassphrase covers an incorrect passphrase or a failed authentication tag.
var ErrBadPassphrase = errors.New("wrong passphrase or damaged backup")

// Seal encrypts the ZIP using the legacy MIMOXBK1 format. Its header, including
// the Argon2id parameters, is authenticated by AES-256-GCM.
func Seal(plain []byte, passphrase string) ([]byte, error) {
	if passphrase == "" {
		return nil, errors.New("passphrase is empty")
	}
	header := make([]byte, headerLength)
	copy(header, sealMagic)
	binary.BigEndian.PutUint32(header[8:], sealTime)
	binary.BigEndian.PutUint32(header[12:], sealMemory)
	header[16] = sealThreads
	if _, err := rand.Read(header[saltOffset:]); err != nil {
		return nil, fmt.Errorf("generate backup salt and nonce: %w", err)
	}
	gcm, err := sealCipher(passphrase, header)
	if err != nil {
		return nil, err
	}
	return gcm.Seal(header, header[nonceOffset:], plain, header), nil
}

// Open authenticates and decrypts a legacy MIMOXBK1 backup.
func Open(sealed []byte, passphrase string) ([]byte, error) {
	if len(sealed) < headerLength+16 || !bytes.HasPrefix(sealed, []byte(sealMagic)) {
		return nil, errors.New("not an encrypted MimoX backup")
	}
	header := sealed[:headerLength]
	t := binary.BigEndian.Uint32(header[8:])
	m := binary.BigEndian.Uint32(header[12:])
	p := header[16]
	if t == 0 || t > 16 || m < 8*1024 || m > 1024*1024 || p == 0 || p > 16 {
		return nil, errors.New("unsupported backup parameters")
	}
	gcm, err := sealCipher(passphrase, header)
	if err != nil {
		return nil, err
	}
	plain, err := gcm.Open(nil, header[nonceOffset:], sealed[headerLength:], header)
	if err != nil {
		return nil, ErrBadPassphrase
	}
	return plain, nil
}

func sealCipher(passphrase string, header []byte) (cipher.AEAD, error) {
	t := binary.BigEndian.Uint32(header[8:])
	m := binary.BigEndian.Uint32(header[12:])
	key := argon2.IDKey([]byte(passphrase), header[saltOffset:nonceOffset], t, m, header[16], 32)
	defer clear(key)
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("create backup cipher: %w", err)
	}
	return cipher.NewGCM(block)
}
