// Package ogg écrit des fichiers Ogg Opus (RFC 7845) à partir de paquets Opus
// déjà encodés.
//
// Sans décoder ni réencoder : un vocal ou une piste d'appel est la suite des
// paquets qui ont voyagé, mise en pages. C'est ce qui rend l'enregistrement
// gratuit côté serveur, et sans perte.
package ogg

import (
	"encoding/binary"
	"errors"
	"io"
	"math/rand/v2"
	"time"
)

const (
	sampleRate = 48000
	// preSkip est le délai d'amorçage de l'encodeur libopus à 48 kHz : les
	// lecteurs retirent ces échantillons du début.
	preSkip = 312
	// packetsPerPage regroupe une seconde de paquets de 20 ms par page. Une
	// page par paquet coûterait 28 octets d'en-tête toutes les 20 ms — près
	// de la moitié du débit de la voix.
	packetsPerPage = 50
)

type Writer struct {
	w       io.Writer
	serial  uint32
	pageSeq uint32
	granule int64
	pending [][]byte
	closed  bool
}

// NewWriter écrit les deux pages d'en-tête (OpusHead, OpusTags) et renvoie
// un écrivain prêt à recevoir des paquets mono 48 kHz.
func NewWriter(w io.Writer) (*Writer, error) {
	o := &Writer{w: w, serial: rand.Uint32()}

	head := make([]byte, 19)
	copy(head, "OpusHead")
	head[8] = 1 // version
	head[9] = 1 // canaux
	binary.LittleEndian.PutUint16(head[10:12], preSkip)
	binary.LittleEndian.PutUint32(head[12:16], sampleRate)
	// gain de sortie (2 octets) et famille de mappage (1) restent à zéro.
	if err := o.page([][]byte{head}, 0, flagBOS); err != nil {
		return nil, err
	}

	const vendor = "phono"
	tags := make([]byte, 8+4+len(vendor)+4)
	copy(tags, "OpusTags")
	binary.LittleEndian.PutUint32(tags[8:12], uint32(len(vendor)))
	copy(tags[12:], vendor)
	if err := o.page([][]byte{tags}, 0, 0); err != nil {
		return nil, err
	}
	return o, nil
}

// WritePacket ajoute un paquet qui porte `samples` échantillons à 48 kHz
// (960 pour 20 ms).
func (o *Writer) WritePacket(packet []byte, samples int) error {
	if o.closed {
		return errors.New("ogg: writer closed")
	}
	o.pending = append(o.pending, append([]byte(nil), packet...))
	o.granule += int64(samples)
	if len(o.pending) >= packetsPerPage {
		return o.flush(0)
	}
	return nil
}

// Duration est la durée écrite jusqu'ici, pré-amorçage retiré.
func (o *Writer) Duration() time.Duration {
	samples := max(o.granule-preSkip, 0)
	return time.Duration(samples) * time.Second / sampleRate
}

// Close écrit la dernière page, marquée fin de flux. Elle ne ferme pas le
// io.Writer sous-jacent.
func (o *Writer) Close() error {
	if o.closed {
		return nil
	}
	o.closed = true
	return o.flush(flagEOS)
}

func (o *Writer) flush(flags byte) error {
	if len(o.pending) == 0 && flags&flagEOS == 0 {
		return nil
	}
	err := o.page(o.pending, o.granule, flags)
	o.pending = o.pending[:0]
	return err
}

const (
	flagBOS byte = 0x02
	flagEOS byte = 0x04
)

func (o *Writer) page(packets [][]byte, granule int64, flags byte) error {
	// La table des segments : chaque paquet est découpé en tranches de 255,
	// et une tranche de moins de 255 (éventuellement 0) clôt le paquet.
	var segments []byte
	size := 0
	for _, p := range packets {
		n := len(p)
		for n >= 255 {
			segments = append(segments, 255)
			n -= 255
		}
		segments = append(segments, byte(n))
		size += len(p)
	}
	if len(segments) > 255 {
		return errors.New("ogg: page too large")
	}

	page := make([]byte, 27+len(segments), 27+len(segments)+size)
	copy(page, "OggS")
	page[4] = 0 // version
	page[5] = flags
	binary.LittleEndian.PutUint64(page[6:14], uint64(granule))
	binary.LittleEndian.PutUint32(page[14:18], o.serial)
	binary.LittleEndian.PutUint32(page[18:22], o.pageSeq)
	// page[22:26] : CRC, calculé une fois la page complète.
	page[26] = byte(len(segments))
	copy(page[27:], segments)
	for _, p := range packets {
		page = append(page, p...)
	}
	binary.LittleEndian.PutUint32(page[22:26], crc(page))

	o.pageSeq++
	_, err := o.w.Write(page)
	return err
}

// Le CRC d'Ogg : polynôme 0x04C11DB7, non réfléchi, valeur initiale 0 — pas
// celui de hash/crc32, qui est réfléchi.
var crcTable = func() [256]uint32 {
	var t [256]uint32
	for i := range t {
		r := uint32(i) << 24
		for range 8 {
			if r&0x80000000 != 0 {
				r = r<<1 ^ 0x04C11DB7
			} else {
				r <<= 1
			}
		}
		t[i] = r
	}
	return t
}()

func crc(b []byte) uint32 {
	var c uint32
	for _, x := range b {
		c = c<<8 ^ crcTable[byte(c>>24)^x]
	}
	return c
}
