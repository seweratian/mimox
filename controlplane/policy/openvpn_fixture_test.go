package policy

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/binary"
	"encoding/pem"
	"fmt"
	"math/big"
	"strings"
	"testing"
	"time"
)

// OpenVPNMaterial is synthetic OpenVPN credential material made at test
// time: a CA, a client certificate it signed with the matching key, a key
// that matches nothing, and well-formed control-channel keys.
type OpenVPNMaterial struct {
	CA, Cert, Key, StrangerKey, StaticKey, TLSCryptV2 string
}

// NewOpenVPNMaterial makes fresh material; nothing is real or reused.
func NewOpenVPNMaterial(t testing.TB) OpenVPNMaterial {
	t.Helper()
	key := func() *ecdsa.PrivateKey {
		k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		return k
	}
	encodeKey := func(k *ecdsa.PrivateKey) string {
		der, err := x509.MarshalPKCS8PrivateKey(k)
		if err != nil {
			t.Fatal(err)
		}
		return string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
	}
	caKey, clientKey := key(), key()
	ca := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "synthetic CA"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), IsCA: true,
		BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	caDER, err := x509.CreateCertificate(rand.Reader, ca, ca, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	client := &x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "synthetic client"},
		NotBefore: ca.NotBefore, NotAfter: ca.NotAfter, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}
	clientDER, err := x509.CreateCertificate(rand.Reader, client, ca, &clientKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	var static strings.Builder
	static.WriteString("#\n# 2048 bit OpenVPN static key\n#\n-----BEGIN OpenVPN Static key V1-----\n")
	for i := range 16 {
		fmt.Fprintf(&static, "%032x\n", i+1)
	}
	static.WriteString("-----END OpenVPN Static key V1-----\n")
	// Kc (256 bytes), then WKc: tag, wrapped Kc, metadata, and its length.
	const wkc = 32 + 256 + 12 + 2
	raw := make([]byte, 256+wkc)
	for i := range raw {
		raw[i] = byte(i)
	}
	binary.BigEndian.PutUint16(raw[len(raw)-2:], wkc)
	return OpenVPNMaterial{
		CA:          string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER})),
		Cert:        string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: clientDER})),
		Key:         encodeKey(clientKey),
		StrangerKey: encodeKey(key()),
		StaticKey:   static.String(),
		TLSCryptV2:  string(pem.EncodeToMemory(&pem.Block{Type: "OpenVPN tls-crypt-v2 client key", Bytes: raw})),
	}
}
