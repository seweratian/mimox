//go:build mimox_openwrt

// Package udphealth probes a single DNS question over the candidate's
// authenticated, proxy-bound SOCKS listener. Never retry over system DNS.
package udphealth

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"time"

	"github.com/seweratian/mimox/controlplane/adapter/shared"
)

var invalid = errors.New("invalid probe response")
var question = []byte("\x07example\x03com\x00\x00\x01\x00\x01")

func validDNS(reply, query []byte) bool {
	if len(reply) < len(query)+16 || !bytes.Equal(reply[:2], query[:2]) || reply[2]&0xfa != 0x80 || reply[3]&15 != 0 || binary.BigEndian.Uint16(reply[4:]) != 1 || binary.BigEndian.Uint16(reply[6:]) == 0 || !bytes.Equal(reply[12:len(query)], question) {
		return false
	}
	// An A response for example.com must carry at least one complete address.
	b := reply[len(query):]
	if bytes.HasPrefix(b, []byte{0xc0, 12}) {
		b = b[2:]
	} else if bytes.HasPrefix(b, question[:len(question)-4]) {
		b = b[len(question)-4:]
	} else {
		return false
	}
	return len(b) >= 14 && bytes.Equal(b[:4], []byte{0, 1, 0, 1}) && binary.BigEndian.Uint16(b[8:]) == 4
}

func probe(ctx context.Context, e shared.SOCKSEndpoint, resolver string, stream bool) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
	defer cancel()
	ip := net.ParseIP(resolver)
	atyp := byte(4)
	if v4 := ip.To4(); v4 != nil {
		ip = v4
		atyp = 1
	}
	if ip == nil {
		return 0, invalid
	}
	addr := shared.Address(e.Port)
	tcp, err := (&net.Dialer{}).DialContext(ctx, "tcp4", addr)
	if err != nil {
		return 0, err
	}
	defer tcp.Close()
	deadline, _ := ctx.Deadline()
	if err = tcp.SetDeadline(deadline); err != nil {
		return 0, err
	}
	exchange := func(send, want []byte) error {
		if _, err := tcp.Write(send); err != nil {
			return err
		}
		recv := make([]byte, len(want))
		if _, err := io.ReadFull(tcp, recv); err != nil {
			return err
		}
		if !bytes.Equal(recv, want) {
			return invalid
		}
		return nil
	}
	if err = exchange([]byte{5, 1, 2}, []byte{5, 2}); err != nil {
		return 0, err
	}
	auth := append([]byte{1, byte(len(e.User))}, e.User...)
	auth = append(append(auth, byte(len(e.Password))), e.Password...)
	if err = exchange(auth, []byte{1, 0}); err != nil {
		return 0, err
	}
	query := append([]byte{0, 0, 1, 0, 0, 1, 0, 0, 0, 0, 0, 0}, question...)
	if _, err = rand.Read(query[:2]); err != nil {
		return 0, err
	}
	if stream {
		start := time.Now()
		req := append([]byte{5, 1, 0, atyp}, ip...)
		if err = exchange(append(req, 0, 53), []byte{5, 0, 0, 1}); err != nil {
			return 0, err
		}
		var bound [6]byte
		if _, err = io.ReadFull(tcp, bound[:]); err != nil {
			return 0, err
		}
		if _, err = tcp.Write(append([]byte{0, byte(len(query))}, query...)); err != nil {
			return 0, err
		}
		if _, err = io.ReadFull(tcp, bound[:2]); err != nil {
			return 0, err
		}
		n := binary.BigEndian.Uint16(bound[:])
		var buf [4096]byte
		if int(n) > len(buf) {
			return 0, invalid
		}
		if _, err = io.ReadFull(tcp, buf[:n]); err != nil {
			return 0, err
		}
		if !validDNS(buf[:n], query) {
			return 0, invalid
		}
		return max(1, int(time.Since(start).Milliseconds())), nil
	}
	udp, err := (&net.Dialer{}).DialContext(ctx, "udp4", addr)
	if err != nil {
		return 0, err
	}
	defer udp.Close()
	if err = udp.SetDeadline(deadline); err != nil {
		return 0, err
	}
	port := udp.LocalAddr().(*net.UDPAddr).Port
	if err = exchange([]byte{5, 3, 0, 1, 127, 0, 0, 1, byte(port >> 8), byte(port)}, []byte{5, 0, 0, 1}); err != nil {
		return 0, err
	}
	var bound [6]byte
	if _, err = io.ReadFull(tcp, bound[:]); err != nil {
		return 0, err
	}
	// Never send to a relay address supplied by an untrusted peer.
	if int(binary.BigEndian.Uint16(bound[4:])) != e.Port {
		return 0, invalid
	}
	header := append([]byte{0, 0, 0, atyp}, ip...)
	header = append(header, 0, 53)
	start := time.Now()
	if _, err = udp.Write(append(header, query...)); err != nil {
		return 0, err
	}
	var buf [1500]byte
	n, err := udp.Read(buf[:])
	if err != nil {
		return 0, err
	}
	if n < len(header) || !bytes.Equal(buf[:len(header)], header) || !validDNS(buf[len(header):n], query) {
		return 0, invalid
	}
	return max(1, int(time.Since(start).Milliseconds())), nil
}
