// Package opus enveloppe libopus, avec les réglages de goul-audio
// (src/codec.zig) : 48 kHz mono, application VOIP, VBR contraint, FEC, DTX.
//
// Mêmes réglages, parce que le téléphone décode ce que ce SDK encode : un
// agent ne doit pas sonner autrement qu'un humain.
package opus

/*
#cgo pkg-config: opus
#include <opus.h>

// opus_encoder_ctl est variadique, et cgo n'appelle pas de fonction
// variadique : d'où ces trois enveloppes.
static int phono_encoder_setup(OpusEncoder *enc, opus_int32 bitrate) {
	int err;
	if ((err = opus_encoder_ctl(enc, OPUS_SET_BITRATE(bitrate))) != OPUS_OK) return err;
	if ((err = opus_encoder_ctl(enc, OPUS_SET_VBR(1))) != OPUS_OK) return err;
	if ((err = opus_encoder_ctl(enc, OPUS_SET_VBR_CONSTRAINT(1))) != OPUS_OK) return err;
	if ((err = opus_encoder_ctl(enc, OPUS_SET_INBAND_FEC(1))) != OPUS_OK) return err;
	if ((err = opus_encoder_ctl(enc, OPUS_SET_PACKET_LOSS_PERC(5))) != OPUS_OK) return err;
	return opus_encoder_ctl(enc, OPUS_SET_DTX(1));
}
*/
import "C"

import (
	"errors"
	"fmt"
	"runtime"
	"unsafe"
)

const (
	SampleRate     = 48000
	FrameSamples   = 960
	DefaultBitrate = 24000
	maxPacket      = 1024
)

type Encoder struct {
	enc *C.OpusEncoder
	out []byte
}

func NewEncoder(bitrate int) (*Encoder, error) {
	var code C.int
	enc := C.opus_encoder_create(SampleRate, 1, C.OPUS_APPLICATION_VOIP, &code)
	if code != C.OPUS_OK {
		return nil, codecError("encoder_create", code)
	}
	if code := C.phono_encoder_setup(enc, C.opus_int32(bitrate)); code != C.OPUS_OK {
		C.opus_encoder_destroy(enc)
		return nil, codecError("encoder_ctl", code)
	}
	e := &Encoder{enc: enc, out: make([]byte, maxPacket)}
	runtime.SetFinalizer(e, (*Encoder).Close)
	return e, nil
}

// Encode compresse exactement 20 ms (960 échantillons). Le paquet renvoyé est
// une copie : l'appelant peut le garder.
func (e *Encoder) Encode(pcm []int16) ([]byte, error) {
	if e.enc == nil {
		return nil, errors.New("opus: encoder closed")
	}
	if len(pcm) != FrameSamples {
		return nil, fmt.Errorf("opus: frame must be %d samples, got %d", FrameSamples, len(pcm))
	}
	n := C.opus_encode(e.enc, (*C.opus_int16)(unsafe.Pointer(&pcm[0])), FrameSamples,
		(*C.uchar)(unsafe.Pointer(&e.out[0])), C.opus_int32(len(e.out)))
	if n < 0 {
		return nil, codecError("encode", n)
	}
	return append([]byte(nil), e.out[:n]...), nil
}

func (e *Encoder) Close() {
	if e.enc != nil {
		C.opus_encoder_destroy(e.enc)
		e.enc = nil
	}
}

type Decoder struct {
	dec *C.OpusDecoder
}

func NewDecoder() (*Decoder, error) {
	var code C.int
	dec := C.opus_decoder_create(SampleRate, 1, &code)
	if code != C.OPUS_OK {
		return nil, codecError("decoder_create", code)
	}
	d := &Decoder{dec: dec}
	runtime.SetFinalizer(d, (*Decoder).Close)
	return d, nil
}

// Decode écrit le PCM d'un paquet dans pcm (au moins 960 échantillons, plus
// pour un paquet de plus de 20 ms) et renvoie le nombre d'échantillons.
func (d *Decoder) Decode(packet []byte, pcm []int16) (int, error) {
	if d.dec == nil {
		return 0, errors.New("opus: decoder closed")
	}
	if len(packet) == 0 {
		return d.Conceal(pcm)
	}
	n := C.opus_decode(d.dec, (*C.uchar)(unsafe.Pointer(&packet[0])), C.opus_int32(len(packet)),
		(*C.opus_int16)(unsafe.Pointer(&pcm[0])), C.int(len(pcm)), 0)
	if n < 0 {
		return 0, codecError("decode", n)
	}
	return int(n), nil
}

// Conceal invente 20 ms plausibles à la place d'une trame perdue — ce que
// libopus fait bien mieux qu'un silence inséré.
func (d *Decoder) Conceal(pcm []int16) (int, error) {
	if d.dec == nil {
		return 0, errors.New("opus: decoder closed")
	}
	n := C.opus_decode(d.dec, nil, 0, (*C.opus_int16)(unsafe.Pointer(&pcm[0])), FrameSamples, 0)
	if n < 0 {
		return 0, codecError("conceal", n)
	}
	return int(n), nil
}

func (d *Decoder) Close() {
	if d.dec != nil {
		C.opus_decoder_destroy(d.dec)
		d.dec = nil
	}
}

func codecError(op string, code C.int) error {
	return fmt.Errorf("opus %s: %s", op, C.GoString(C.opus_strerror(code)))
}
