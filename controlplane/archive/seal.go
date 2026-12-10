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

	// The header's Argon2id parameters are read before its GCM tag can be
	// checked, so they are a cost an unauthenticated sender chooses. Open
	// accepts only this budget: at most 64 MiB and 4 passes on 4 lanes.
	// Every MimoX version has written t=2, m=19 MiB, p=1.
	maxOpenTime    = 4
	minOpenMemory  = 8 * 1024
	maxOpenMemory  = 64 * 1024
	maxOpenThreads = 4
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
	if t == 0 || t > maxOpenTime || m < minOpenMemory || m > maxOpenMemory || p == 0 || p > maxOpenThreads {
		return nil, fmt.Errorf("unsupported backup key parameters (time %d, memory %d KiB, threads %d)", t, m, p)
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
