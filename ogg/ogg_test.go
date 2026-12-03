package ogg

import (
	"bytes"
	"io"
	"testing"
	"time"
)

func TestRoundTrip(t *testing.T) {
	var buf bytes.Buffer
	w, err := NewWriter(&buf)
	if err != nil {
		t.Fatal(err)
	}

	// 130 paquets : deux pages pleines et une partielle, plus un paquet de
	// 300 octets qui doit être découpé en deux segments.
	var want [][]byte
	for i := range 130 {
		size := 3 + i%60
		if i == 77 {
			size = 300
		}
		p := bytes.Repeat([]byte{byte(i)}, size)
		want = append(want, p)
		if err := w.WritePacket(p, 960); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}

	if got, wantDur := w.Duration(), 130*20*time.Millisecond-time.Duration(preSkip)*time.Second/sampleRate; got != wantDur {
		t.Errorf("Duration = %v, want %v", got, wantDur)
	}

	r, err := NewReader(&buf)
	if err != nil {
		t.Fatal(err)
	}
	for i, p := range want {
		got, err := r.ReadPacket()
		if err != nil {
			t.Fatalf("packet %d: %v", i, err)
		}
		if !bytes.Equal(got, p) {
			t.Fatalf("packet %d differs: %d bytes, want %d", i, len(got), len(p))
		}
	}
	if _, err := r.ReadPacket(); err != io.EOF {
		t.Fatalf("after last packet: %v, want EOF", err)
	}
}

func TestCorruptionIsDetected(t *testing.T) {
	var buf bytes.Buffer
	w, _ := NewWriter(&buf)
	_ = w.WritePacket([]byte{1, 2, 3}, 960)
	_ = w.Close()

	raw := buf.Bytes()
	raw[len(raw)-1] ^= 0xFF

	r, err := NewReader(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.ReadPacket(); err == nil {
		t.Fatal("a flipped byte was not detected")
	}
}
