package archive

import (
	"bytes"
	"encoding/binary"
	"errors"
	"runtime"
	"testing"
	"time"
)

// forged returns a sealed backup whose header asks for the given Argon2id
// cost; the ciphertext after it is junk.
func forged(t, m uint32, p byte) []byte {
	b := make([]byte, headerLength+64)
	copy(b, sealMagic)
	binary.BigEndian.PutUint32(b[8:], t)
	binary.BigEndian.PutUint32(b[12:], m)
	b[16] = p
	return b
}

// allocatedBy reports the bytes f allocated.
func allocatedBy(f func()) uint64 {
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	f()
	runtime.ReadMemStats(&after)
	return after.TotalAlloc - before.TotalAlloc
}

func TestOpenRefusesACostlyHeaderBeforeDerivingAKey(t *testing.T) {
	for name, h := range map[string][]byte{
		"memory 1 GiB":         forged(2, 1024*1024, 1),
		"memory 128 MiB":       forged(2, 128*1024, 1),
		"time 16, threads 16":  forged(16, 19*1024, 16),
		"time 5":               forged(5, 19*1024, 1),
		"threads 5":            forged(2, 19*1024, 5),
		"memory under 8 MiB":   forged(2, 4*1024, 1),
		"time 0":               forged(0, 19*1024, 1),
		"threads 0":            forged(2, 19*1024, 0),
		"time at uint32 limit": forged(^uint32(0), 64*1024, 4),
	} {
		t.Run(name, func(t *testing.T) {
			var err error
			start := time.Now()
			bytes := allocatedBy(func() { _, err = Open(h, "anything") })
			took := time.Since(start)
			if err == nil || errors.Is(err, ErrBadPassphrase) {
				t.Fatalf("Open = %v, want a parameter refusal", err)
			}
			// IDKey would allocate the whole memory cost (8 MiB at least).
			if bytes > 1<<20 || took > 100*time.Millisecond {
				t.Fatalf("refusal allocated %d bytes in %s", bytes, took)
			}
		})
	}
}

func TestOpenWithinBudgetChecksTheTag(t *testing.T) {
	sealed, err := Seal([]byte("catalog"), "synthetic-password")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := Open(sealed, "synthetic-password"); err != nil || !bytes.Equal(got, []byte("catalog")) {
		t.Fatalf("Open(Seal) = %q, %v", got, err)
	}
	if h := sealed[:headerLength]; binary.BigEndian.Uint32(h[8:]) != 2 || binary.BigEndian.Uint32(h[12:]) != 19*1024 || h[16] != 1 {
		t.Fatalf("Seal wrote t=%d m=%d p=%d, the parameters every version has written", binary.BigEndian.Uint32(h[8:]), binary.BigEndian.Uint32(h[12:]), h[16])
	}
	damaged := bytes.Clone(sealed)
	damaged[len(damaged)-1] ^= 1
	if _, err := Open(damaged, "synthetic-password"); !errors.Is(err, ErrBadPassphrase) {
		t.Fatalf("damaged tag = %v, want ErrBadPassphrase", err)
	}
	// The budget's edge is accepted: a forged header at the limit reaches
	// the tag check, which fails.
	if _, err := Open(forged(1, 8*1024, 1), "anything"); !errors.Is(err, ErrBadPassphrase) {
		t.Fatalf("smallest budget = %v, want ErrBadPassphrase", err)
	}
}
