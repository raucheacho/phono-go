package voice

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"math"

	"github.com/raucheacho/phono-go/internal/opus"
	"github.com/raucheacho/phono-go/ogg"
)

// Resample convertit du PCM mono d'une fréquence à une autre, par
// interpolation linéaire. Suffisant pour la voix entre 8, 16, 24 et 48 kHz —
// ce que sortent les TTS et qu'attendent les STT. Pas pour de la musique.
func Resample(pcm []int16, from, to int) []int16 {
	if from == to || len(pcm) == 0 {
		return append([]int16(nil), pcm...)
	}
	n := int(int64(len(pcm)) * int64(to) / int64(from))
	out := make([]int16, n)
	step := float64(from) / float64(to)
	for i := range out {
		pos := float64(i) * step
		j := int(pos)
		if j >= len(pcm)-1 {
			out[i] = pcm[len(pcm)-1]
			continue
		}
		frac := pos - float64(j)
		out[i] = int16(float64(pcm[j])*(1-frac) + float64(pcm[j+1])*frac)
	}
	return out
}

// Level renvoie le niveau d'une trame en dBFS : 0 pour le plein niveau,
// environ -90 pour le silence numérique. Une voix proche du micro dépasse
// couramment -35 ; c'est un seuil de départ raisonnable pour détecter que
// l'humain parle (et déclencher Interrupt).
func Level(pcm []int16) float64 {
	if len(pcm) == 0 {
		return -90
	}
	var sum float64
	for _, v := range pcm {
		f := float64(v) / 32768
		sum += f * f
	}
	rms := math.Sqrt(sum / float64(len(pcm)))
	if rms < 1e-5 {
		return -90
	}
	return 20 * math.Log10(rms)
}

// BytesToPCM lit du PCM 16 bits little-endian — le format « pcm » brut que
// renvoient la plupart des API de TTS.
func BytesToPCM(b []byte) []int16 {
	out := make([]int16, len(b)/2)
	for i := range out {
		out[i] = int16(binary.LittleEndian.Uint16(b[2*i:]))
	}
	return out
}

// PCMToBytes est l'inverse : ce qu'attendent la plupart des API de STT.
func PCMToBytes(pcm []int16) []byte {
	out := make([]byte, 2*len(pcm))
	for i, v := range pcm {
		binary.LittleEndian.PutUint16(out[2*i:], uint16(v))
	}
	return out
}

// EncodeOgg fait un vocal (Ogg Opus) de PCM 48 kHz mono, pour SendVoice.
func EncodeOgg(pcm []int16) ([]byte, error) {
	if len(pcm) == 0 {
		return nil, errors.New("voice: empty audio")
	}
	enc, err := opus.NewEncoder(opus.DefaultBitrate)
	if err != nil {
		return nil, err
	}
	defer enc.Close()

	var buf bytes.Buffer
	w, err := ogg.NewWriter(&buf)
	if err != nil {
		return nil, err
	}
	frame := make([]int16, FrameSamples)
	for off := 0; off < len(pcm); off += FrameSamples {
		n := copy(frame, pcm[off:])
		clear(frame[n:])
		packet, err := enc.Encode(frame)
		if err != nil {
			return nil, err
		}
		if err := w.WritePacket(packet, FrameSamples); err != nil {
			return nil, err
		}
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// DecodeOgg relit un vocal reçu en PCM 48 kHz mono.
func DecodeOgg(r io.Reader) ([]int16, error) {
	rd, err := ogg.NewReader(r)
	if err != nil {
		return nil, err
	}
	dec, err := opus.NewDecoder()
	if err != nil {
		return nil, err
	}
	defer dec.Close()

	// 120 ms : la plus longue trame qu'Opus autorise.
	buf := make([]int16, FrameSamples*6)
	var out []int16
	for {
		packet, err := rd.ReadPacket()
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return nil, err
		}
		n, err := dec.Decode(packet, buf)
		if err != nil {
			return nil, err
		}
		out = append(out, buf[:n]...)
	}
}
