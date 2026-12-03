package voice

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	phono "github.com/raucheacho/phono-go"
)

// Brancher un agent vocal, quel qu'il soit : Phono transporte la voix,
// l'agent garde ses oreilles (STT), son cerveau et sa voix (TTS).
//
//	voice.Serve(ctx, client, voice.Options{Rate: 16000}, func(ctx context.Context, call *voice.Call) {
//		call.OnSpeech(func(pcm []int16) { stt.Feed(pcm) })   // ce que dit l'appelant, à 16 kHz
//		for reply := range agent.Replies(ctx) {
//			call.Write(tts.Speak(reply))                      // ce que dit l'agent, à 16 kHz
//		}
//	})                                                        // le handler rend la main : on raccroche
//
// Serve décroche les appels qui sonnent ; Dial en passe un. Les deux donnent
// le même Call.

// Options règle Serve et Dial.
type Options struct {
	// Rate est la fréquence du PCM côté agent, dans les deux sens : 8000,
	// 16000, 24000 ou 48000 (défaut). Ce que sort le TTS, ce qu'attend le STT.
	Rate int
	// Accept décide de décrocher (Serve). nil : tout appel qui sonne. Phono a
	// déjà filtré qui peut joindre l'agent (son organisation, ses contacts) ;
	// Accept restreint encore, par exemple à quelques identifiants.
	Accept func(ctx context.Context, call *phono.Call) bool
	// MaxCalls borne les appels en même temps (Serve) ; au-delà, l'appel est
	// refusé, comme une ligne occupée. 0 : sans limite.
	MaxCalls int
	// OnError reçoit les erreurs d'un appel qui n'empêchent pas de servir les
	// suivants (décrocher, rejoindre l'audio). nil : ignorées.
	OnError func(callID string, err error)
}

func (o Options) rate() int {
	if o.Rate <= 0 {
		return SampleRate
	}
	return o.Rate
}

func (o Options) fail(callID string, err error) {
	if o.OnError != nil && err != nil {
		o.OnError(callID, err)
	}
}

// ErrNotAnswered : l'appel de Dial s'est terminé sans être décroché.
var ErrNotAnswered = errors.New("voice: call not answered")

// ErrCallEnded : l'appel est fini, on n'y parle plus.
var ErrCallEnded = errors.New("voice: call ended")

// Call est un appel décroché, vu de l'agent : il écoute l'autre et lui parle,
// en PCM à Options.Rate.
type Call struct {
	// Info est l'appel tel que Phono l'a donné au décroché.
	Info *phono.Call
	// Peer est l'autre : l'appelant pour Serve, l'appelé pour Dial. Qui il est
	// pour l'agent (équipe, contact…) : client.Lookup(Peer.Handle).Relation.
	Peer phono.Handle

	client *phono.Client
	self   string
	rate   int
	audio  *phono.Audio
	sess   *Session

	mu     sync.Mutex
	speech []func(pcm []int16)

	ctx    context.Context
	cancel context.CancelFunc
	once   sync.Once
}

// ID est l'identifiant Phono de l'appel.
func (c *Call) ID() string { return c.Info.ID }

// OnSpeech reçoit ce que disent les autres participants, trame par trame
// (20 ms), à Options.Rate. pcm est à copier pour être gardé.
func (c *Call) OnSpeech(handler func(pcm []int16)) {
	c.mu.Lock()
	c.speech = append(c.speech, handler)
	c.mu.Unlock()
}

// Write met en file du PCM à Options.Rate : il part au rythme réel. Non
// bloquant ; Drain attend la fin de la phrase.
func (c *Call) Write(pcm []int16) error {
	if c.ctx.Err() != nil {
		return ErrCallEnded
	}
	return c.sess.Write(Resample(pcm, c.rate, SampleRate))
}

// Interrupt fait taire l'agent tout de suite : l'appelant a repris la parole.
func (c *Call) Interrupt() { c.sess.Interrupt() }

// Speaking dit s'il reste de la voix de l'agent à envoyer.
func (c *Call) Speaking() bool { return c.sess.Speaking() }

// Pending est la durée de voix encore en file.
func (c *Call) Pending() time.Duration { return c.sess.Pending() }

// Drain attend que l'agent ait fini de parler, que l'appel finisse, ou ctx.
func (c *Call) Drain(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		select {
		case <-c.ctx.Done():
			cancel()
		case <-ctx.Done():
		}
	}()
	err := c.sess.Drain(ctx)
	if c.ctx.Err() != nil {
		return ErrCallEnded
	}
	return err
}

// Done est fermé quand l'appel finit, quel que soit le côté qui raccroche.
func (c *Call) Done() <-chan struct{} { return c.ctx.Done() }

// Hangup raccroche et libère l'audio. Sans effet sur un appel déjà fini.
func (c *Call) Hangup() error {
	var err error
	if c.ctx.Err() == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		_, err = c.client.Hangup(ctx, c.Info.ID)
		cancel()
	}
	c.end()
	return err
}

// end libère tout, une fois.
func (c *Call) end() {
	c.once.Do(func() {
		c.cancel()
		// L'audio d'abord : plus aucune trame n'arrive aux décodeurs fermés.
		c.audio.Close()
		c.sess.Close()
	})
}

// open rejoint l'audio d'un appel et construit le Call.
func open(ctx context.Context, client *phono.Client, info *phono.Call, self string, rate int) (*Call, error) {
	audio, err := client.JoinAudio(ctx, info)
	if err != nil {
		return nil, err
	}
	sess, err := Open(audio)
	if err != nil {
		audio.Close()
		return nil, err
	}
	c := &Call{Info: info, client: client, self: self, rate: rate, audio: audio, sess: sess}
	for _, p := range info.Participants {
		if p.Handle.ID != self {
			c.Peer = p.Handle
			break
		}
	}
	if c.Peer.ID == "" && info.InitiatedBy.ID != self {
		c.Peer = info.InitiatedBy
	}
	c.ctx, c.cancel = context.WithCancel(context.Background())
	sess.OnSpeech(func(sender string, pcm []int16) {
		if sender == self {
			return
		}
		out := pcm
		if rate != SampleRate {
			out = Resample(pcm, SampleRate, rate)
		}
		c.mu.Lock()
		hs := c.speech
		c.mu.Unlock()
		for _, h := range hs {
			h(out)
		}
	})
	go c.watch()
	return c, nil
}

// watch libère l'appel quand Phono le dit fini. Serve le sait plus tôt par
// l'événement call.ended ; ceci couvre Dial et un événement manqué.
func (c *Call) watch() {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-c.ctx.Done():
			return
		case <-ticker.C:
		}
		ctx, cancel := context.WithTimeout(c.ctx, 5*time.Second)
		info, err := c.client.GetCall(ctx, c.Info.ID)
		cancel()
		if err == nil && info.Status == phono.CallEnded {
			c.end()
			return
		}
	}
}

// Serve décroche les appels qui arrivent à cet identifiant et donne chacun à
// handler, dans sa propre goroutine. L'appel est raccroché quand handler rend
// la main ; le ctx de handler est annulé quand l'autre raccroche.
//
// Serve rend la main à l'annulation de ctx (en raccrochant les appels en
// cours) ou si la clé est révoquée.
func Serve(ctx context.Context, client *phono.Client, opt Options, handler func(ctx context.Context, call *Call)) error {
	me, err := client.Me(ctx)
	if err != nil {
		return err
	}
	self := me.Handle.ID

	var (
		mu     sync.Mutex
		active = map[string]*Call{}
		taking = map[string]bool{}
		wg     sync.WaitGroup
	)

	take := func(info *phono.Call) {
		defer wg.Done()
		defer func() {
			mu.Lock()
			delete(taking, info.ID)
			mu.Unlock()
		}()
		if opt.Accept != nil && !opt.Accept(ctx, info) {
			_, err := client.Reject(ctx, info.ID)
			opt.fail(info.ID, err)
			return
		}
		answered, err := client.Answer(ctx, info.ID)
		if err != nil {
			// Raccroché entre-temps, ou décroché ailleurs.
			opt.fail(info.ID, err)
			return
		}
		call, err := open(ctx, client, answered, self, opt.rate())
		if err != nil {
			opt.fail(info.ID, err)
			_, _ = client.Hangup(context.Background(), info.ID)
			return
		}
		mu.Lock()
		active[info.ID] = call
		mu.Unlock()
		defer func() {
			mu.Lock()
			delete(active, info.ID)
			mu.Unlock()
			_ = call.Hangup()
		}()

		hctx, cancel := context.WithCancel(ctx)
		defer cancel()
		go func() {
			select {
			case <-call.Done():
				cancel()
			case <-hctx.Done():
			}
		}()
		handler(hctx, call)
	}

	err = client.Listen(ctx, func(ev phono.Event) {
		switch ev.Type {
		case phono.EventCallRinging:
			info, err := ev.Call()
			if err != nil || info.InitiatedBy.ID == self {
				return
			}
			mu.Lock()
			if taking[info.ID] || active[info.ID] != nil {
				mu.Unlock()
				return
			}
			if opt.MaxCalls > 0 && len(active)+len(taking) >= opt.MaxCalls {
				mu.Unlock()
				go func() {
					_, err := client.Reject(ctx, info.ID)
					opt.fail(info.ID, err)
				}()
				return
			}
			taking[info.ID] = true
			wg.Add(1)
			mu.Unlock()
			go take(info)
		case phono.EventCallEnded:
			info, err := ev.Call()
			if err != nil {
				return
			}
			mu.Lock()
			call := active[info.ID]
			mu.Unlock()
			if call != nil {
				call.end()
			}
		}
	})
	wg.Wait()
	return err
}

// Dial appelle `to` et attend qu'il décroche. Le Call rendu est à raccrocher
// avec Hangup. Si personne ne décroche : ErrNotAnswered. Annuler ctx pendant
// la sonnerie annule l'appel.
func Dial(ctx context.Context, client *phono.Client, to string, opt Options) (*Call, error) {
	me, err := client.Me(ctx)
	if err != nil {
		return nil, err
	}
	info, err := client.Call(ctx, to)
	if err != nil {
		return nil, err
	}
	// L'audio est rejoint pendant la sonnerie, comme le fait l'app : rien de
	// ce que dit l'autre en décrochant n'est perdu.
	call, err := open(ctx, client, info, me.Handle.ID, opt.rate())
	if err != nil {
		_, _ = client.Cancel(context.Background(), info.ID)
		return nil, err
	}
	answered, err := client.WaitCall(ctx, info.ID, func(c *phono.Call) bool { return c.Status != phono.CallRinging })
	if err != nil {
		_, _ = client.Cancel(context.Background(), info.ID)
		call.end()
		return nil, err
	}
	if answered.Status != phono.CallActive {
		call.end()
		reason := ""
		if answered.EndReason != nil {
			reason = *answered.EndReason
		}
		return nil, fmt.Errorf("%w (%s)", ErrNotAnswered, reason)
	}
	answered.Audio = info.Audio
	call.Info = answered
	return call, nil
}
