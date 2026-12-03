// Package phono est le SDK Go de Phono : écrire, laisser un vocal, appeler,
// écouter ses événements, et parler dans un appel.
//
//	client := phono.New("https://phonoapi.raucheacho.com", os.Getenv("PHONO_API_KEY"))
//	msg, err := client.SendText(ctx, "jean.acme", "Votre colis arrive.")
//
// Une clé API agit au nom d'un identifiant (@bot.acme) : ce SDK fait
// exactement ce que fait l'app d'un humain, ni plus ni moins.
//
// Ce paquet est sans cgo. L'audio y circule en paquets Opus ; pour du PCM —
// écrire comme un TTS, lire ce que dit l'humain — voir le paquet voice.
package phono

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type Client struct {
	baseURL string
	key     string
	http    *http.Client
	// identity : avec une clé serveur, l'identité au nom de laquelle agir (As).
	identity string
}

type Option func(*Client)

// WithHTTPClient remplace le client HTTP (délais, proxy, tests).
func WithHTTPClient(h *http.Client) Option { return func(c *Client) { c.http = h } }

// New crée un client. key est une clé API (phk_…), un jeton d'appareil
// (phd_…) ou un jeton client (pht_…) : tous agissent au nom d'un identifiant.
// Avec une clé serveur (phs_…), le client gère les identités de votre
// application (CreateIdentity, ClientToken…) et agit pour l'une d'elles avec As.
func New(baseURL, key string, opts ...Option) *Client {
	c := &Client{
		baseURL: strings.TrimRight(baseURL, "/"),
		key:     key,
		http:    &http.Client{Timeout: 30 * time.Second},
	}
	for _, o := range opts {
		o(c)
	}
	return c
}

// Error est une réponse d'erreur de l'API.
type Error struct {
	Status  int    `json:"-"`
	Code    string `json:"error"`
	Message string `json:"message"`
	// Un appel qui n'aboutit pas (occupé, introuvable, pas en contact) :
	// l'annonce d'opérateur que l'appelant devrait entendre.
	Announcement *Announcement `json:"announcement,omitempty"`
}

func (e *Error) Error() string {
	return fmt.Sprintf("phono: %d %s: %s", e.Status, e.Code, e.Message)
}

// IsNotFound, IsConflict : les deux erreurs qu'un appelant traite le plus.
func IsNotFound(err error) bool { e, ok := err.(*Error); return ok && e.Status == http.StatusNotFound }
func IsConflict(err error) bool { e, ok := err.(*Error); return ok && e.Status == http.StatusConflict }

func (c *Client) do(ctx context.Context, method, path string, body, out any) error {
	var rd io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, rd)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return c.send(req, out)
}

func (c *Client) send(req *http.Request, out any) error {
	req.Header.Set("Authorization", "Bearer "+c.key)
	if c.identity != "" {
		req.Header.Set("X-Phono-Identity", c.identity)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode/100 != 2 {
		apiErr := &Error{Status: resp.StatusCode}
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		if json.Unmarshal(raw, apiErr) != nil || apiErr.Code == "" {
			apiErr.Code, apiErr.Message = "http_error", strings.TrimSpace(string(raw))
		}
		return apiErr
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// --- identité ----------------------------------------------------------------

// Me renvoie l'identifiant au nom duquel ce client agit.
func (c *Client) Me(ctx context.Context) (*Me, error) {
	var me Me
	return &me, c.do(ctx, http.MethodGet, "/v1/me", nil, &me)
}

// Announcement : une annonce d'opérateur, jouée chez l'appelant quand un
// appel n'aboutit pas. Code : « busy » (en ligne), « unavailable » (pas de
// réponse, refusé, pas en contact), « not_assigned » (identifiant inconnu).
// URL : un Ogg Opus public, celui de l'organisation ou celui de Phono.
type Announcement struct {
	Code string `json:"code"`
	Lang string `json:"lang"`
	URL  string `json:"url"`
}

// Announcements : les annonces de l'organisation de ce client, par code.
// lang : « fr », « en »… ou "" pour la langue par défaut.
func (c *Client) Announcements(ctx context.Context, lang string) (map[string]Announcement, error) {
	var out struct {
		Announcements map[string]Announcement `json:"announcements"`
	}
	path := "/v1/announcements"
	if lang != "" {
		path += "?lang=" + url.QueryEscape(lang)
	}
	return out.Announcements, c.do(ctx, http.MethodGet, path, nil, &out)
}

// AnnouncementFor : l'annonce d'un appel terminé sans avoir eu lieu (pas de
// réponse, refusé), ou "".
func AnnouncementFor(call *Call) string {
	if call == nil || call.AnsweredAt != nil || call.EndReason == nil {
		return ""
	}
	if *call.EndReason == "missed" || *call.EndReason == "declined" {
		return "unavailable"
	}
	return ""
}

// Lookup trouve un identifiant : « jean.acme » ou « @jean.acme ».
func (c *Client) Lookup(ctx context.Context, handle string) (*Handle, error) {
	var h Handle
	return &h, c.do(ctx, http.MethodGet, "/v1/handles/"+url.PathEscape(handle), nil, &h)
}

// --- contacts ----------------------------------------------------------------

// Contacts : l'équipe, les contacts acceptés et les correspondants récents.
// C'est ce que voit l'agent avant d'appeler ou d'écrire : tout ce qui est
// dans Team et Contacts est joignable.
func (c *Client) Contacts(ctx context.Context) (*Contacts, error) {
	var out Contacts
	return &out, c.do(ctx, http.MethodGet, "/v1/contacts", nil, &out)
}

// RequestContact demande à joindre `to` (hors de votre organisation), avec un
// mot facultatif. Rend la relation qui en résulte : RelationOutgoing, ou
// RelationContact si `to` vous avait déjà demandé.
func (c *Client) RequestContact(ctx context.Context, to, note string) (string, error) {
	body := map[string]any{"to": to}
	if note != "" {
		body["note"] = note
	}
	var out struct {
		Relation string `json:"relation"`
	}
	err := c.do(ctx, http.MethodPost, "/v1/contact-requests", body, &out)
	return out.Relation, err
}

// ContactRequests : les demandes reçues et envoyées.
func (c *Client) ContactRequests(ctx context.Context) (*ContactRequests, error) {
	var out ContactRequests
	return &out, c.do(ctx, http.MethodGet, "/v1/contact-requests", nil, &out)
}

// AcceptContact accepte la demande de `handle`.
func (c *Client) AcceptContact(ctx context.Context, handle string) error {
	return c.do(ctx, http.MethodPost, "/v1/contact-requests/"+url.PathEscape(handle)+"/accept", nil, nil)
}

// DeclineContact refuse la demande de `handle` ; il n'en est pas prévenu.
func (c *Client) DeclineContact(ctx context.Context, handle string) error {
	return c.do(ctx, http.MethodPost, "/v1/contact-requests/"+url.PathEscape(handle)+"/decline", nil, nil)
}

// RemoveContact retire `handle` de vos contacts, ou annule votre demande.
func (c *Client) RemoveContact(ctx context.Context, handle string) error {
	return c.do(ctx, http.MethodDelete, "/v1/contacts/"+url.PathEscape(handle), nil, nil)
}

// Block : plus rien de `handle` — ni message, ni appel, ni demande.
func (c *Client) Block(ctx context.Context, handle string) error {
	return c.do(ctx, http.MethodPut, "/v1/blocks/"+url.PathEscape(handle), nil, nil)
}

// Unblock lève le blocage ; le contact n'est pas rétabli pour autant.
func (c *Client) Unblock(ctx context.Context, handle string) error {
	return c.do(ctx, http.MethodDelete, "/v1/blocks/"+url.PathEscape(handle), nil, nil)
}

// Blocked : les identifiants que vous avez bloqués.
func (c *Client) Blocked(ctx context.Context) ([]ContactRequest, error) {
	var out []ContactRequest
	return out, c.do(ctx, http.MethodGet, "/v1/blocks", nil, &out)
}

// --- messages ----------------------------------------------------------------

func (c *Client) SendText(ctx context.Context, to, text string) (*Message, error) {
	var m Message
	return &m, c.do(ctx, http.MethodPost, "/v1/messages", map[string]string{"to": to, "text": text}, &m)
}

// SendVoice envoie un vocal : l'audio que vous avez produit (enregistrement,
// synthèse vocale de votre agent…). Ogg Opus passe tel quel ; WAV, MP3, M4A,
// WebM, FLAC… sont convertis par Phono. Phono transporte : il ne génère aucun
// son. Pour du PCM brut sans en-tête, voir SendVoicePCM.
func (c *Client) SendVoice(ctx context.Context, to string, audio io.Reader) (*Message, error) {
	return c.sendVoice(ctx, to, audio, 0)
}

// SendVoicePCM envoie du PCM 16 bits little-endian mono brut, à sampleRate Hz
// (8000 à 48000) — la sortie typique d'un moteur de synthèse en streaming.
func (c *Client) SendVoicePCM(ctx context.Context, to string, pcm []byte, sampleRate int) (*Message, error) {
	return c.sendVoice(ctx, to, bytes.NewReader(pcm), sampleRate)
}

func (c *Client) sendVoice(ctx context.Context, to string, audio io.Reader, sampleRate int) (*Message, error) {
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	if err := form.WriteField("to", to); err != nil {
		return nil, err
	}
	if sampleRate > 0 {
		if err := form.WriteField("sample_rate", strconv.Itoa(sampleRate)); err != nil {
			return nil, err
		}
	}
	part, err := form.CreateFormFile("audio", "voice")
	if err != nil {
		return nil, err
	}
	if _, err := io.Copy(part, audio); err != nil {
		return nil, err
	}
	if err := form.Close(); err != nil {
		return nil, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/v1/messages/voice", &body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", form.FormDataContentType())
	var m Message
	return &m, c.send(req, &m)
}

func (c *Client) Conversations(ctx context.Context) ([]Conversation, error) {
	var out []Conversation
	return out, c.do(ctx, http.MethodGet, "/v1/conversations", nil, &out)
}

// Messages lit le fil avec un identifiant, du plus récent au plus ancien.
// before (optionnel) remonte le fil : passer le CreatedAt du plus ancien reçu.
func (c *Client) Messages(ctx context.Context, with string, before *time.Time, limit int) ([]Message, error) {
	q := url.Values{"with": {with}}
	if before != nil {
		q.Set("before", before.UTC().Format(time.RFC3339Nano))
	}
	if limit > 0 {
		q.Set("limit", fmt.Sprint(limit))
	}
	var out struct {
		Messages []Message `json:"messages"`
	}
	return out.Messages, c.do(ctx, http.MethodGet, "/v1/messages?"+q.Encode(), nil, &out)
}

// React pose votre réaction (un emoji) sur un message, ou remplace la vôtre.
func (c *Client) React(ctx context.Context, messageID, emoji string) (*Message, error) {
	var m Message
	return &m, c.do(ctx, http.MethodPut, "/v1/messages/"+url.PathEscape(messageID)+"/reaction",
		map[string]string{"emoji": emoji}, &m)
}

// Unreact retire votre réaction.
func (c *Client) Unreact(ctx context.Context, messageID string) (*Message, error) {
	var m Message
	return &m, c.do(ctx, http.MethodDelete, "/v1/messages/"+url.PathEscape(messageID)+"/reaction", nil, &m)
}

// SetActivity annonce à `to` que vous écrivez (ActivityTyping), que vous
// préparez un vocal (ActivityRecording), ou que c'est fini (ActivityIdle).
// Répétez toutes les 3 s tant que ça dure : l'autre l'efface sans nouvelle.
func (c *Client) SetActivity(ctx context.Context, to, state string) error {
	return c.do(ctx, http.MethodPost, "/v1/activity", map[string]string{"to": to, "state": state}, nil)
}

// AvatarURL : l'adresse publique d'une photo de profil ("" sans photo).
func (c *Client) AvatarURL(h Handle) string {
	if h.AvatarID == "" {
		return ""
	}
	return c.baseURL + "/v1/avatars/" + url.PathEscape(h.AvatarID)
}

// SetAvatar remplace votre photo de profil : JPEG, PNG ou WebP, 2 Mo au plus.
func (c *Client) SetAvatar(ctx context.Context, image io.Reader) (*Me, error) {
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	part, err := form.CreateFormFile("image", "avatar")
	if err != nil {
		return nil, err
	}
	if _, err := io.Copy(part, image); err != nil {
		return nil, err
	}
	if err := form.Close(); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, c.baseURL+"/v1/me/avatar", &body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", form.FormDataContentType())
	var me Me
	return &me, c.send(req, &me)
}

// DeleteAvatar retire votre photo de profil.
func (c *Client) DeleteAvatar(ctx context.Context) (*Me, error) {
	var me Me
	return &me, c.do(ctx, http.MethodDelete, "/v1/me/avatar", nil, &me)
}

func (c *Client) MarkRead(ctx context.Context, conversationID string) error {
	return c.do(ctx, http.MethodPost, "/v1/conversations/"+url.PathEscape(conversationID)+"/read", nil, nil)
}

// Media télécharge un vocal ou une piste d'appel (Ogg Opus).
func (c *Client) Media(ctx context.Context, mediaID string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/v1/media/"+url.PathEscape(mediaID), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.key)
	if c.identity != "" {
		req.Header.Set("X-Phono-Identity", c.identity)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return nil, &Error{Status: resp.StatusCode, Code: "http_error", Message: resp.Status}
	}
	return io.ReadAll(resp.Body)
}

// --- appels ------------------------------------------------------------------

type callEnvelope struct {
	Call  Call              `json:"call"`
	Audio *AudioCredentials `json:"audio"`
}

func (e callEnvelope) result() *Call {
	call := e.Call
	call.Audio = e.Audio
	return &call
}

// Call appelle un identifiant. On est dans l'appel tout de suite (il sonne
// chez l'autre) : call.Audio permet déjà de rejoindre l'audio.
func (c *Client) Call(ctx context.Context, to string) (*Call, error) {
	var env callEnvelope
	err := c.do(ctx, http.MethodPost, "/v1/calls", map[string]string{"to": to}, &env)
	return env.result(), err
}

// Connect met deux identifiants en relation : les deux sonnent, et ce client
// n'est pas dans l'appel. « Appelle ce client et passe-le à Jean. »
func (c *Client) Connect(ctx context.Context, a, b string) (*Call, error) {
	var env callEnvelope
	err := c.do(ctx, http.MethodPost, "/v1/calls", map[string]any{"connect": []string{a, b}}, &env)
	return env.result(), err
}

func (c *Client) GetCall(ctx context.Context, callID string) (*Call, error) {
	var call Call
	return &call, c.do(ctx, http.MethodGet, "/v1/calls/"+url.PathEscape(callID), nil, &call)
}

func (c *Client) Calls(ctx context.Context, limit int) ([]Call, error) {
	var out []Call
	return out, c.do(ctx, http.MethodGet, fmt.Sprintf("/v1/calls?limit=%d", max(limit, 1)), nil, &out)
}

func (c *Client) callAction(ctx context.Context, callID, action string) (*Call, error) {
	var env callEnvelope
	err := c.do(ctx, http.MethodPost, "/v1/calls/"+url.PathEscape(callID)+"/"+action, nil, &env)
	return env.result(), err
}

// Answer décroche ; l'appel renvoyé porte de quoi rejoindre l'audio.
func (c *Client) Answer(ctx context.Context, callID string) (*Call, error) {
	return c.callAction(ctx, callID, "answer")
}

func (c *Client) Reject(ctx context.Context, callID string) (*Call, error) {
	return c.callAction(ctx, callID, "reject")
}

func (c *Client) Hangup(ctx context.Context, callID string) (*Call, error) {
	return c.callAction(ctx, callID, "hangup")
}

// Cancel annule un appel qu'on a lancé et qui sonne encore.
func (c *Client) Cancel(ctx context.Context, callID string) (*Call, error) {
	return c.callAction(ctx, callID, "cancel")
}

// AudioCredentials redemande de quoi rejoindre l'audio d'un appel décroché.
func (c *Client) AudioCredentials(ctx context.Context, callID string) (*AudioCredentials, error) {
	var a AudioCredentials
	return &a, c.do(ctx, http.MethodPost, "/v1/calls/"+url.PathEscape(callID)+"/audio", nil, &a)
}

// WaitCall interroge l'appel jusqu'à ce que done le dise fini, ou que ctx
// expire. Pour réagir sans attendre, préférer Listen.
func (c *Client) WaitCall(ctx context.Context, callID string, done func(*Call) bool) (*Call, error) {
	ticker := time.NewTicker(400 * time.Millisecond)
	defer ticker.Stop()
	for {
		call, err := c.GetCall(ctx, callID)
		if err != nil {
			return nil, err
		}
		if done(call) {
			return call, nil
		}
		select {
		case <-ctx.Done():
			return call, ctx.Err()
		case <-ticker.C:
		}
	}
}
