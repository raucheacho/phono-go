// Package wire est le format de trame audio de Phono — celui de goul-audio,
// transcrit à l'octet près.
//
//	┌──────────────┬────────┬─────────────────┐
//	│ stream_id u32│ seq u16│ paquet Opus ... │
//	└──────────────┴────────┴─────────────────┘
//	       4            2           n          little-endian
//
// Chaque trame porte 20 ms d'audio, 48 kHz, mono. Le téléphone, le navigateur
// et ce SDK ne peuvent pas diverger sur ce format : la référence est
// core/src/frame.zig de github.com/raucheacho/goul, et ce fichier doit la suivre.
package wire

import (
	"encoding/binary"
	"errors"
)

const (
	HeaderLen  = 6
	MaxPayload = 1024

	SampleRate   = 48000
	FrameMs      = 20
	FrameSamples = SampleRate * FrameMs / 1000 // 960

	// Event est le nom d'événement Konet des trames audio. Un seul caractère :
	// il voyage cinquante fois par seconde.
	Event = "a"
)

var (
	ErrTooShort        = errors.New("wire: trame trop courte")
	ErrPayloadTooLarge = errors.New("wire: paquet Opus trop grand")
)

type Frame struct {
	// StreamID marque une prise de parole. Un nouveau StreamID dit au tampon
	// de lecture de ne pas hériter du retard du flux précédent.
	StreamID uint32
	// Seq ne sert pas à l'ordre — TCP le garantit — mais à voir le trou quand
	// le serveur jette des trames.
	Seq     uint16
	Payload []byte
}

// Encode écrit la trame dans un nouveau tampon.
func Encode(f Frame) ([]byte, error) {
	if len(f.Payload) > MaxPayload {
		return nil, ErrPayloadTooLarge
	}
	out := make([]byte, HeaderLen+len(f.Payload))
	binary.LittleEndian.PutUint32(out[0:4], f.StreamID)
	binary.LittleEndian.PutUint16(out[4:6], f.Seq)
	copy(out[HeaderLen:], f.Payload)
	return out, nil
}

// Decode lit une trame. Payload partage la mémoire de b.
func Decode(b []byte) (Frame, error) {
	if len(b) < HeaderLen {
		return Frame{}, ErrTooShort
	}
	payload := b[HeaderLen:]
	if len(payload) > MaxPayload {
		return Frame{}, ErrPayloadTooLarge
	}
	return Frame{
		StreamID: binary.LittleEndian.Uint32(b[0:4]),
		Seq:      binary.LittleEndian.Uint16(b[4:6]),
		Payload:  payload,
	}, nil
}

// Distance compte les trames entre previous et current, seq bouclant à 16
// bits : 1 pour deux trames consécutives, 0 pour un doublon, n>1 quand n-1
// trames manquent.
func Distance(previous, current uint16) uint16 {
	return current - previous
}

// Silence est un paquet Opus valide de 20 ms de silence (CELT, mode code 0).
// Il comble les trous d'un enregistrement — DTX, coupure — pour que toutes
// les pistes restent sur la même horloge.
var Silence = []byte{0xF8, 0xFF, 0xFE}
