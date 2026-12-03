package phono

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"math/rand/v2"
	"mime/multipart"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"sync"
	"time"

	konet "github.com/raucheacho/konet/sdk/go"

	"github.com/raucheacho/phono-go/wire"
)

// Le talkie : des canaux fermés d'une organisation, où l'on parle à tour de
// rôle comme à la radio. Un agent y fait ce que fait un humain : il écoute ce
// qui se dit (en direct, ou par les transmissions transcrites), et prend la
// parole — avec un fichier (Speak) ou en direct (JoinChannel puis Press).
//
//	ch, _ := client.CreateChannel(ctx, "Livreurs", []string{"amina.acme", "karim.acme"})
//	client.Speak(ctx, ch.ID, bytes.NewReader(wav), "reponse.wav")

type ChannelMember struct {
	Handle
	Role string `json:"role"`
	// Status : « invited » tant que l'invitation n'est pas acceptée.
	Status   string    `json:"status"`
	JoinedAt time.Time `json:"joined_at"`
}

type Channel struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Personal : le canal d'un compte personnel (sur invitation, 12 membres).
	Personal         bool            `json:"personal"`
	MaxMembers       int             `json:"max_members"`
	Record           bool            `json:"record"`
	CreatedAt        time.Time       `json:"created_at"`
	Members          []ChannelMember `json:"members"`
	LastTransmission *Transmission   `json:"last_transmission,omitempty"`
}

// Transmission : une prise de parole, de la prise du canal à sa remise.
type Transmission struct {
	ID         string    `json:"id"`
	ChannelID  string    `json:"channel_id"`
	Speaker    *Handle   `json:"speaker,omitempty"`
	MediaID    *string   `json:"media_id,omitempty"`
	DurationMs int       `json:"duration_ms"`
	Gaps       int       `json:"gaps"`
	Transcript *string   `json:"transcript,omitempty"`
	StartedAt  time.Time `json:"started_at"`
	EndedAt    time.Time `json:"ended_at"`
}

// CreateChannel crée un canal avec des membres de votre organisation ; vous
// en êtes l'administrateur.
func (c *Client) CreateChannel(ctx context.Context, name string, members []string) (*Channel, error) {
	var ch Channel
	return &ch, c.do(ctx, http.MethodPost, "/v1/channels", map[string]any{"name": name, "members": members}, &ch)
}

func (c *Client) Channels(ctx context.Context) ([]Channel, error) {
	var out []Channel
	return out, c.do(ctx, http.MethodGet, "/v1/channels", nil, &out)
}

func (c *Client) Channel(ctx context.Context, id string) (*Channel, error) {
	var ch Channel
	return &ch, c.do(ctx, http.MethodGet, "/v1/channels/"+url.PathEscape(id), nil, &ch)
}

func (c *Client) RenameChannel(ctx context.Context, id, name string) (*Channel, error) {
	var ch Channel
	return &ch, c.do(ctx, http.MethodPatch, "/v1/channels/"+url.PathEscape(id), map[string]string{"name": name}, &ch)
}

func (c *Client) AddChannelMember(ctx context.Context, id, handle string) (*Channel, error) {
	var ch Channel
	return &ch, c.do(ctx, http.MethodPost, "/v1/channels/"+url.PathEscape(id)+"/members", map[string]string{"handle": handle}, &ch)
}

// RemoveChannelMember retire un membre ; avec votre propre identifiant, vous partez.
func (c *Client) RemoveChannelMember(ctx context.Context, id, handle string) error {
	return c.do(ctx, http.MethodDelete, "/v1/channels/"+url.PathEscape(id)+"/members/"+url.PathEscape(bareHandle(handle)), nil, nil)
}

// AcceptChannel accepte l'invitation à un canal (channel.invited).
func (c *Client) AcceptChannel(ctx context.Context, id string) (*Channel, error) {
	var ch Channel
	return &ch, c.do(ctx, http.MethodPost, "/v1/channels/"+url.PathEscape(id)+"/accept", nil, &ch)
}

// DeclineChannel refuse l'invitation.
func (c *Client) DeclineChannel(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodPost, "/v1/channels/"+url.PathEscape(id)+"/decline", nil, nil)
}

func (c *Client) DeleteChannel(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodDelete, "/v1/channels/"+url.PathEscape(id), nil, nil)
}

// Transmissions : les prises de parole du canal, la plus récente d'abord.
func (c *Client) Transmissions(ctx context.Context, id string, before *time.Time, limit int) ([]Transmission, error) {
	q := url.Values{}
	if before != nil {
		q.Set("before", before.UTC().Format(time.RFC3339Nano))
	}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	var out []Transmission
	path := "/v1/channels/" + url.PathEscape(id) + "/transmissions"
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	return out, c.do(ctx, http.MethodGet, path, nil, &out)
}

// ErrFloorBusy : quelqu'un parle déjà sur le canal. On ne coupe pas la parole.
var ErrFloorBusy = errors.New("phono: quelqu'un parle sur le canal")

// Speak prend la parole avec un fichier audio que votre agent a produit (WAV,
// MP3, Ogg Opus…). Phono prend le canal à votre nom et le diffuse en temps
// réel ; la réponse arrive dès que le canal est pris. ErrFloorBusy si
// quelqu'un parle.
func (c *Client) Speak(ctx context.Context, channelID string, audio io.Reader, filename string) (time.Duration, error) {
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	part, err := form.CreateFormFile("audio", filename)
	if err != nil {
		return 0, err
	}
	if _, err := io.Copy(part, audio); err != nil {
		return 0, err
	}
	if err := form.Close(); err != nil {
		return 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		c.baseURL+"/v1/channels/"+url.PathEscape(channelID)+"/transmissions", &body)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", form.FormDataContentType())
	var out struct {
		DurationMs int `json:"duration_ms"`
	}
	if err := c.send(req, &out); err != nil {
		var apiErr *Error
		if errors.As(err, &apiErr) && apiErr.Code == "floor_busy" {
			return 0, ErrFloorBusy
		}
		return 0, err
	}
	return time.Duration(out.DurationMs) * time.Millisecond, nil
}

// ChannelAudio : de quoi rejoindre le canal en direct sur Konet.
func (c *Client) ChannelAudio(ctx context.Context, id string) (*AudioCredentials, error) {
	var a AudioCredentials
	return &a, c.do(ctx, http.MethodPost, "/v1/channels/"+url.PathEscape(id)+"/audio", nil, &a)
}

// --- en direct ------------------------------------------------------------------------

// Talkie : la présence d'un client sur un canal, en direct. Il entend chaque
// prise de parole en trames Opus de 20 ms et peut prendre le canal (Press),
// parler (SendOpus), puis le rendre (Release) — comme le bouton d'un talkie.
type Talkie struct {
	client  *konet.Client
	channel *konet.Channel
	event   string

	mu       sync.Mutex
	holder   string
	streamID uint32
	seq      uint16
	frames   []func(speaker string, f wire.Frame)
	floors   []func(holder string)
	online   []string
	presence []func(online []string)
}

// JoinChannel rejoint un canal en direct.
func (c *Client) JoinChannel(ctx context.Context, id string) (*Talkie, error) {
	creds, err := c.ChannelAudio(ctx, id)
	if err != nil {
		return nil, err
	}
	t := &Talkie{client: konet.New(creds.URL, creds.Token), event: creds.Event}
	if t.event == "" {
		t.event = wire.Event
	}
	if err := t.client.Connect(ctx); err != nil {
		return nil, err
	}
	t.channel = t.client.Channel(creds.Topic, konet.WithBinaryMode(konet.BinaryExclusive))
	t.channel.On("konet:floor", func(payload interface{}) {
		var f struct {
			Holder *string `json:"holder"`
		}
		_ = konet.MarshalPayload(payload, &f)
		holder := ""
		if f.Holder != nil {
			holder = *f.Holder
		}
		t.mu.Lock()
		t.holder = holder
		handlers := append([]func(string){}, t.floors...)
		t.mu.Unlock()
		for _, h := range handlers {
			h(holder)
		}
	})
	// Qui écoute : la présence de Phoenix, un état complet (presence_state)
	// puis des différences (presence_diff). Le SDK Go de Konet ne la tient
	// pas : on la tient ici.
	present := map[string]bool{}
	publish := func() {
		ids := make([]string, 0, len(present))
		for id := range present {
			if id != "" && id != "talkie-listener" {
				ids = append(ids, id)
			}
		}
		sort.Strings(ids)
		t.mu.Lock()
		t.online = ids
		handlers := append([]func([]string){}, t.presence...)
		t.mu.Unlock()
		for _, h := range handlers {
			h(ids)
		}
	}
	t.channel.On("presence_state", func(payload interface{}) {
		var state map[string]json.RawMessage
		_ = konet.MarshalPayload(payload, &state)
		t.mu.Lock()
		clear(present)
		for id := range state {
			present[id] = true
		}
		t.mu.Unlock()
		publish()
	})
	t.channel.On("presence_diff", func(payload interface{}) {
		var diff struct {
			Joins  map[string]json.RawMessage `json:"joins"`
			Leaves map[string]json.RawMessage `json:"leaves"`
		}
		_ = konet.MarshalPayload(payload, &diff)
		t.mu.Lock()
		for id := range diff.Leaves {
			delete(present, id)
		}
		for id := range diff.Joins {
			present[id] = true
		}
		t.mu.Unlock()
		publish()
	})
	t.channel.OnBinary(t.event, func(data []byte) {
		f, err := wire.Decode(data)
		if err != nil {
			return
		}
		f.Payload = append([]byte(nil), f.Payload...)
		t.mu.Lock()
		speaker := t.holder
		handlers := append([]func(string, wire.Frame){}, t.frames...)
		t.mu.Unlock()
		for _, h := range handlers {
			h(speaker, f)
		}
	})
	if err := t.channel.Subscribe(ctx); err != nil {
		t.client.Disconnect()
		return nil, err
	}
	return t, nil
}

// OnFrame reçoit les trames de la prise en cours ; speaker est l'id de
// l'identifiant qui tient le canal, posé par le serveur.
func (t *Talkie) OnFrame(handler func(speaker string, f wire.Frame)) {
	t.mu.Lock()
	t.frames = append(t.frames, handler)
	t.mu.Unlock()
}

// OnFloor : quelqu'un prend le canal (son id), ou le rend ("").
func (t *Talkie) OnFloor(handler func(holder string)) {
	t.mu.Lock()
	t.floors = append(t.floors, handler)
	t.mu.Unlock()
}

// OnPresence : la liste des identifiants à l'écoute, à chaque changement.
func (t *Talkie) OnPresence(handler func(online []string)) {
	t.mu.Lock()
	t.presence = append(t.presence, handler)
	t.mu.Unlock()
}

// Online : qui écoute le canal en ce moment.
func (t *Talkie) Online() []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]string(nil), t.online...)
}

// Holder : qui parle en ce moment, "" si personne.
func (t *Talkie) Holder() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.holder
}

// Press prend le canal. ErrFloorBusy si quelqu'un parle.
func (t *Talkie) Press(ctx context.Context) error {
	if _, err := t.channel.AcquireFloor(ctx); err != nil {
		return ErrFloorBusy
	}
	t.mu.Lock()
	t.streamID = rand.Uint32()
	t.seq = 0
	t.mu.Unlock()
	return nil
}

// SendOpus envoie un paquet Opus de 20 ms, canal tenu. Le rythme (une trame
// toutes les 20 ms) est à la charge de l'appelant.
func (t *Talkie) SendOpus(packet []byte) error {
	t.mu.Lock()
	f := wire.Frame{StreamID: t.streamID, Seq: t.seq, Payload: packet}
	t.seq++
	t.mu.Unlock()
	data, err := wire.Encode(f)
	if err != nil {
		return err
	}
	return t.channel.SendBinary(t.event, data)
}

// Release rend le canal.
func (t *Talkie) Release(ctx context.Context) error {
	return t.channel.ReleaseFloor(ctx)
}

// Close quitte le canal (et le rend s'il était tenu).
func (t *Talkie) Close() {
	t.client.Disconnect()
}

func bareHandle(h string) string {
	if len(h) > 0 && h[0] == '@' {
		return h[1:]
	}
	return h
}
