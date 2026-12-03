// Package voice parle et écoute dans un appel Phono, en PCM.
//
//	call, _ := client.Call(ctx, "jean.acme")
//	audio, _ := client.JoinAudio(ctx, call)
//	s, _ := voice.Open(audio)
//	s.OnSpeech(func(sender string, pcm []int16) { stt.Feed(pcm) })  // ce que dit l'humain
//	s.Write(voice.Resample(ttsPCM, 24000, voice.SampleRate))       // ce que dit l'agent
//
// Écrire est non bloquant : le PCM est mis en file et envoyé au rythme réel,
// une trame toutes les 20 ms — exactement comme un TTS qui streame. Interrupt
// vide la file d'un coup : c'est le barge-in.
//
// Requiert cgo et libopus (pkg-config opus).
package voice

import (
	"context"
	"errors"
	"sync"
	"time"

	phono "github.com/raucheacho/phono-go"
	"github.com/raucheacho/phono-go/internal/opus"
	"github.com/raucheacho/phono-go/wire"
)

const (
	SampleRate   = wire.SampleRate   // 48 000 Hz, mono
	FrameSamples = wire.FrameSamples // 960 échantillons = 20 ms
)

// silenceGap : au-delà de ce silence en sortie, la prochaine phrase ouvre un
// nouveau flux, et le tampon d'en face repart de zéro au lieu de traîner le
// retard de la précédente.
const silenceGap = 200 * time.Millisecond

type Session struct {
	audio *phono.Audio
	enc   *opus.Encoder

	mu    sync.Mutex
	queue []int16
	// speaking : la dernière trame partie n'était pas la fin de la file.
	speaking bool
	// silentSince : quand la file s'est vidée.
	silentSince time.Time
	// forceNew : le prochain envoi ouvre un nouveau flux (après Interrupt).
	forceNew bool
	closed   bool

	decMu    sync.Mutex
	decoders map[string]*receiver
	speech   []func(sender string, pcm []int16)

	stop chan struct{}
	done chan struct{}
}

type receiver struct {
	dec     *opus.Decoder
	stream  uint32
	lastSeq uint16
	started bool
	pcm     []int16
}

// Open enveloppe l'audio d'un appel et commence à cadencer l'envoi.
func Open(audio *phono.Audio) (*Session, error) {
	enc, err := opus.NewEncoder(opus.DefaultBitrate)
	if err != nil {
		return nil, err
	}
	s := &Session{
		audio:    audio,
		enc:      enc,
		decoders: map[string]*receiver{},
		stop:     make(chan struct{}),
		done:     make(chan struct{}),
	}
	audio.OnFrame(s.receive)
	go s.pump()
	return s, nil
}

// --- parler ------------------------------------------------------------------

// Write met du PCM 48 kHz mono en file. Il rend la main tout de suite ;
// l'audio part au rythme réel. Pour une autre fréquence, passer par Resample.
func (s *Session) Write(pcm []int16) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return errors.New("voice: session closed")
	}
	s.queue = append(s.queue, pcm...)
	return nil
}

// Interrupt jette tout ce qui n'a pas encore été dit. L'humain a repris la
// parole : l'agent se tait à la trame suivante, et le prochain Write ouvre un
// nouveau flux.
func (s *Session) Interrupt() {
	s.mu.Lock()
	s.queue = s.queue[:0]
	s.forceNew = true
	s.speaking = false
	s.silentSince = time.Now()
	s.mu.Unlock()
}

// Speaking dit s'il reste de l'audio à envoyer.
func (s *Session) Speaking() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.queue) > 0
}

// Pending est la durée encore en file.
func (s *Session) Pending() time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	return time.Duration(len(s.queue)) * time.Second / SampleRate
}

// Drain attend que la file soit vide — la fin d'une phrase — ou ctx.
func (s *Session) Drain(ctx context.Context) error {
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for s.Speaking() {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-s.done:
			return errors.New("voice: session closed")
		case <-ticker.C:
		}
	}
	return nil
}

// pump envoie une trame toutes les 20 ms tant qu'il y a quelque chose à dire.
// Une file vide n'envoie rien : le silence ne coûte pas de bande, comme le
// DTX du téléphone.
func (s *Session) pump() {
	defer close(s.done)
	ticker := time.NewTicker(wire.FrameMs * time.Millisecond)
	defer ticker.Stop()
	frame := make([]int16, FrameSamples)

	for {
		select {
		case <-s.stop:
			return
		case <-ticker.C:
		}

		s.mu.Lock()
		if len(s.queue) == 0 {
			if s.speaking {
				s.speaking = false
				s.silentSince = time.Now()
			}
			s.mu.Unlock()
			continue
		}
		newStream := s.forceNew || (!s.speaking && time.Since(s.silentSince) > silenceGap)
		s.speaking, s.forceNew = true, false
		n := copy(frame, s.queue)
		clear(frame[n:]) // la dernière trame d'une phrase, complétée de silence
		s.queue = s.queue[n:]
		s.mu.Unlock()

		if newStream {
			s.audio.NewStream()
		}
		packet, err := s.enc.Encode(frame)
		if err != nil {
			continue
		}
		_ = s.audio.SendOpus(packet)
	}
}

// --- écouter -----------------------------------------------------------------

// OnSpeech reçoit le PCM décodé de chaque participant, trame par trame (20 ms,
// 48 kHz), dans l'ordre d'arrivée. Une trame perdue est remplacée par une
// trame inventée par le décodeur, pour qu'un STT ne voie pas deux moments
// recollés.
//
// Pas de tampon de lecture ici : un agent n'a pas d'horloge de haut-parleur à
// nourrir, il veut chaque trame au plus tôt. Une app qui joue le son a besoin
// du tampon de goul-audio.
//
// pcm est réutilisé après le retour du handler : le copier pour le garder.
func (s *Session) OnSpeech(handler func(sender string, pcm []int16)) {
	s.decMu.Lock()
	s.speech = append(s.speech, handler)
	s.decMu.Unlock()
}

func (s *Session) receive(sender string, f wire.Frame) {
	s.decMu.Lock()
	defer s.decMu.Unlock()

	r, ok := s.decoders[sender]
	if !ok {
		dec, err := opus.NewDecoder()
		if err != nil {
			return
		}
		r = &receiver{dec: dec, pcm: make([]int16, FrameSamples*6)}
		s.decoders[sender] = r
	}

	if r.started && r.stream == f.StreamID {
		gap := wire.Distance(r.lastSeq, f.Seq)
		if gap == 0 {
			return // doublon
		}
		// Quelques trames manquantes sont inventées ; au-delà, c'est une
		// resynchronisation, pas un trou à combler.
		for i := uint16(1); i < gap && i <= 10; i++ {
			if n, err := r.dec.Conceal(r.pcm); err == nil {
				s.emit(sender, r.pcm[:n])
			}
		}
	}
	r.stream, r.lastSeq, r.started = f.StreamID, f.Seq, true

	n, err := r.dec.Decode(f.Payload, r.pcm)
	if err != nil {
		return
	}
	s.emit(sender, r.pcm[:n])
}

func (s *Session) emit(sender string, pcm []int16) {
	for _, h := range s.speech {
		h(sender, pcm)
	}
}

// Close arrête l'envoi et libère les codecs. L'audio, lui, reste ouvert :
// le fermer, c'est audio.Close().
func (s *Session) Close() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	s.mu.Unlock()

	close(s.stop)
	<-s.done
	s.enc.Close()

	s.decMu.Lock()
	for _, r := range s.decoders {
		r.dec.Close()
	}
	s.decMu.Unlock()
}
