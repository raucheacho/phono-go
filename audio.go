package phono

import (
	"context"
	"errors"
	"math/rand/v2"
	"sync"

	konet "github.com/raucheacho/konet/sdk/go"

	"github.com/raucheacho/phono-go/wire"
)

// Audio est la présence d'un client dans le sujet audio d'un appel : il envoie
// et reçoit des paquets Opus de 20 ms, au format de goul-audio.
//
// C'est la couche sans cgo. Pour parler et écouter en PCM, envelopper avec
// voice.Open.
type Audio struct {
	client  *konet.Client
	channel *konet.Channel
	event   string

	mu       sync.Mutex
	streamID uint32
	seq      uint16
	handlers []func(sender string, f wire.Frame)
}

// JoinAudio rejoint l'audio d'un appel. call.Audio doit être présent : il
// l'est au retour de Call et d'Answer. Sinon (reconnexion), il est redemandé.
func (c *Client) JoinAudio(ctx context.Context, call *Call) (*Audio, error) {
	creds := call.Audio
	if creds == nil {
		var err error
		if creds, err = c.AudioCredentials(ctx, call.ID); err != nil {
			return nil, err
		}
	}
	return JoinAudio(ctx, creds)
}

// JoinAudio rejoint l'audio avec des identifiants déjà obtenus.
func JoinAudio(ctx context.Context, creds *AudioCredentials) (*Audio, error) {
	if creds.BinaryMode != "multiplex" {
		return nil, errors.New("phono: call audio must be multiplex")
	}
	a := &Audio{
		client:   konet.New(creds.URL, creds.Token),
		event:    creds.Event,
		streamID: rand.Uint32(),
	}
	if a.event == "" {
		a.event = wire.Event
	}
	// Depuis konet sdk/go v0.6.1, ctx ne borne que l'ouverture : la socket
	// vit jusqu'à Close, même si l'appelant passe le contexte d'une requête.
	if err := a.client.Connect(ctx); err != nil {
		return nil, err
	}
	a.channel = a.client.Channel(creds.Topic, konet.WithBinaryMode(konet.BinaryMultiplex))
	a.channel.OnBinaryFrom(a.event, a.receive)
	if err := a.channel.Subscribe(ctx); err != nil {
		a.Close()
		return nil, err
	}
	return a, nil
}

func (a *Audio) receive(data []byte, sender string) {
	f, err := wire.Decode(data)
	if err != nil {
		return
	}
	// La trame partage la mémoire de la socket : on la copie avant de la
	// confier à des handlers qui peuvent la garder.
	f.Payload = append([]byte(nil), f.Payload...)

	a.mu.Lock()
	handlers := append([]func(string, wire.Frame){}, a.handlers...)
	a.mu.Unlock()
	for _, h := range handlers {
		h(sender, f)
	}
}

// OnFrame enregistre un récepteur de trames. sender est l'id de l'identifiant
// qui parle, posé par le serveur : il n'est pas falsifiable.
func (a *Audio) OnFrame(handler func(sender string, f wire.Frame)) {
	a.mu.Lock()
	a.handlers = append(a.handlers, handler)
	a.mu.Unlock()
}

// SendOpus envoie un paquet Opus de 20 ms dans le flux courant. Le rythme
// (une trame toutes les 20 ms) est à la charge de l'appelant ; voice.Session
// le tient pour du PCM.
func (a *Audio) SendOpus(packet []byte) error {
	a.mu.Lock()
	f := wire.Frame{StreamID: a.streamID, Seq: a.seq, Payload: packet}
	a.seq++
	a.mu.Unlock()

	data, err := wire.Encode(f)
	if err != nil {
		return err
	}
	return a.channel.SendBinary(a.event, data)
}

// NewStream commence une nouvelle prise de parole. Le tampon de lecture d'en
// face jette alors ce qu'il gardait de la précédente : c'est ce qui rend une
// interruption (barge-in) immédiate chez celui qui écoute.
func (a *Audio) NewStream() {
	a.mu.Lock()
	a.streamID = rand.Uint32()
	a.seq = 0
	a.mu.Unlock()
}

// Close quitte l'audio. L'appel, lui, continue : raccrocher, c'est Hangup.
func (a *Audio) Close() {
	a.client.Disconnect()
}
