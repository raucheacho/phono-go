package phono

import (
	"bytes"
	"context"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// Les gestes de messagerie d'un humain, pour un agent : répondre à un message
// précis, corriger, supprimer, joindre une photo ou un document, partager une
// position, chercher, mettre en sourdine, archiver, passer la main, écrire
// dans un petit groupe.

// TextOptions : ce qu'un texte peut porter en plus.
type TextOptions struct {
	// L'id d'un message de la conversation, auquel celui-ci répond.
	ReplyTo string
	// Urgent : passe la sourdine et réveille le téléphone, même en mode
	// Concentration. À l'intérieur de votre organisation seulement.
	Urgent bool
}

// SendTextWith écrit à `to`, en réponse à un message si ReplyTo est donné.
func (c *Client) SendTextWith(ctx context.Context, to, text string, opt TextOptions) (*Message, error) {
	var m Message
	return &m, c.do(ctx, http.MethodPost, "/v1/messages",
		map[string]any{"to": to, "text": text, "reply_to": opt.ReplyTo, "urgent": opt.Urgent}, &m)
}

// SendGroupText écrit dans un groupe dont vous êtes membre.
func (c *Client) SendGroupText(ctx context.Context, groupID, text string, opt TextOptions) (*Message, error) {
	var m Message
	return &m, c.do(ctx, http.MethodPost, "/v1/messages",
		map[string]any{"group": groupID, "text": text, "reply_to": opt.ReplyTo, "urgent": opt.Urgent}, &m)
}

// EditMessage corrige l'un de vos textes, dans les 15 minutes.
func (c *Client) EditMessage(ctx context.Context, messageID, text string) (*Message, error) {
	var m Message
	return &m, c.do(ctx, http.MethodPatch, "/v1/messages/"+url.PathEscape(messageID), map[string]string{"text": text}, &m)
}

// DeleteMessage supprime l'un de vos messages pour tout le monde.
func (c *Client) DeleteMessage(ctx context.Context, messageID string) (*Message, error) {
	var m Message
	return &m, c.do(ctx, http.MethodDelete, "/v1/messages/"+url.PathEscape(messageID), nil, &m)
}

// Attachment à envoyer : le fichier, son nom, et une légende.
type AttachmentInput struct {
	Filename string
	Data     io.Reader
	Caption  string
	ReplyTo  string
}

// SendAttachment envoie une photo (affichée dans le fil) ou un document (PDF,
// tableur…) à `to` — ou, avec group, dans un groupe. 25 Mo au plus.
func (c *Client) SendAttachment(ctx context.Context, to, group string, in AttachmentInput) (*Message, error) {
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	fields := map[string]string{"to": to, "group": group, "caption": in.Caption, "reply_to": in.ReplyTo}
	for k, v := range fields {
		if v != "" {
			if err := form.WriteField(k, v); err != nil {
				return nil, err
			}
		}
	}
	part, err := form.CreateFormFile("file", in.Filename)
	if err != nil {
		return nil, err
	}
	if _, err := io.Copy(part, in.Data); err != nil {
		return nil, err
	}
	if err := form.Close(); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/v1/messages/attachment", &body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", form.FormDataContentType())
	var m Message
	return &m, c.send(req, &m)
}

// SendLocation partage une position, une fois — pas un suivi.
func (c *Client) SendLocation(ctx context.Context, to, group string, loc Location) (*Message, error) {
	var m Message
	return &m, c.do(ctx, http.MethodPost, "/v1/messages/location", map[string]any{
		"to": to, "group": group, "lat": loc.Lat, "lng": loc.Lng, "label": loc.Label,
	}, &m)
}

// SearchHit : un message trouvé, et sa conversation.
type SearchHit struct {
	Message Message   `json:"message"`
	Peer    *Handle   `json:"peer,omitempty"`
	Group   *GroupRef `json:"group,omitempty"`
}

// Search cherche dans vos conversations (textes et transcriptions de vocaux).
func (c *Client) Search(ctx context.Context, query string, limit int) ([]SearchHit, error) {
	q := url.Values{"q": {query}}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	var out []SearchHit
	return out, c.do(ctx, http.MethodGet, "/v1/messages/search?"+q.Encode(), nil, &out)
}

// MarkDelivered : vous avez reçu les messages de la conversation (✓✓ chez l'auteur).
func (c *Client) MarkDelivered(ctx context.Context, conversationID string) error {
	return c.do(ctx, http.MethodPost, "/v1/conversations/"+url.PathEscape(conversationID)+"/delivered", nil, nil)
}

// Mute coupe les notifications d'une conversation jusqu'à `until` (zéro : pour toujours).
func (c *Client) Mute(ctx context.Context, conversationID string, until time.Time) error {
	var body any
	if !until.IsZero() {
		body = map[string]any{"until": until}
	}
	return c.do(ctx, http.MethodPut, "/v1/conversations/"+url.PathEscape(conversationID)+"/mute", body, nil)
}

// Unmute rétablit les notifications.
func (c *Client) Unmute(ctx context.Context, conversationID string) error {
	return c.do(ctx, http.MethodDelete, "/v1/conversations/"+url.PathEscape(conversationID)+"/mute", nil, nil)
}

// Archive range une conversation ; un nouveau message l'en sort.
func (c *Client) Archive(ctx context.Context, conversationID string, archived bool) error {
	method := http.MethodPut
	if !archived {
		method = http.MethodDelete
	}
	return c.do(ctx, method, "/v1/conversations/"+url.PathEscape(conversationID)+"/archive", nil, nil)
}

// Away : votre réponse d'absence. Elle part en votre nom, une fois par jour et
// par conversation, quand vous êtes absent (Always) ou hors de vos horaires.
type Away struct {
	Message string `json:"message"`
	Always  bool   `json:"always"`
	Hours   *Hours `json:"hours,omitempty"`
}

// Hours : un fuseau, et pour chaque jour ouvert (« 1 » = lundi … « 7 ») l'heure
// d'ouverture et de fermeture, « 09:00 ».
type Hours struct {
	TZ   string               `json:"tz"`
	Days map[string][2]string `json:"days"`
}

// SetAway enregistre votre réponse d'absence ; nil la retire.
func (c *Client) SetAway(ctx context.Context, a *Away) error {
	if a == nil {
		return c.do(ctx, http.MethodDelete, "/v1/me/away", nil, nil)
	}
	return c.do(ctx, http.MethodPut, "/v1/me/away", a, nil)
}

// Transfer : une conversation passée à un collègue.
type Transfer struct {
	ID             string    `json:"id"`
	ConversationID string    `json:"conversation_id"`
	From           Handle    `json:"from"`
	To             Handle    `json:"to"`
	Peer           Handle    `json:"peer"`
	Note           string    `json:"note,omitempty"`
	CreatedAt      time.Time `json:"created_at"`
}

// TransferTo passe votre conversation avec `with` à `to`, de votre
// organisation : il lit l'échange qui précède et répond désormais.
func (c *Client) TransferTo(ctx context.Context, with, to, note string) (*Transfer, error) {
	var t Transfer
	return &t, c.do(ctx, http.MethodPost, "/v1/transfers", map[string]string{"with": with, "to": to, "note": note}, &t)
}

// TransferHistory : l'échange qui précède un transfert que vous avez reçu.
func (c *Client) TransferHistory(ctx context.Context, transferID string) ([]Message, error) {
	var out struct {
		Messages []Message `json:"messages"`
	}
	return out.Messages, c.do(ctx, http.MethodGet, "/v1/transfers/"+url.PathEscape(transferID)+"/messages", nil, &out)
}

// Group : un petit groupe fermé (12 membres au plus).
type Group struct {
	ID      string        `json:"id"`
	Title   string        `json:"title"`
	Members []GroupMember `json:"members"`
}

// GroupMember : un membre, et son rôle (admin ou member).
type GroupMember struct {
	Handle
	Role string `json:"role"`
}

// CreateGroup ouvre un groupe avec des identifiants que vous pouvez joindre.
func (c *Client) CreateGroup(ctx context.Context, title string, members []string) (*Group, error) {
	var g Group
	return &g, c.do(ctx, http.MethodPost, "/v1/groups", map[string]any{"title": title, "members": members}, &g)
}

// GetGroup : un groupe dont vous êtes membre.
func (c *Client) GetGroup(ctx context.Context, groupID string) (*Group, error) {
	var g Group
	return &g, c.do(ctx, http.MethodGet, "/v1/groups/"+url.PathEscape(groupID), nil, &g)
}

// GroupMessages lit le fil d'un groupe, le plus récent d'abord.
func (c *Client) GroupMessages(ctx context.Context, groupID string, limit int) ([]Message, error) {
	q := url.Values{"group": {groupID}}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	var out struct {
		Messages []Message `json:"messages"`
	}
	return out.Messages, c.do(ctx, http.MethodGet, "/v1/messages?"+q.Encode(), nil, &out)
}

// AddGroupMember ajoute quelqu'un (administrateur seulement).
func (c *Client) AddGroupMember(ctx context.Context, groupID, handle string) error {
	return c.do(ctx, http.MethodPost, "/v1/groups/"+url.PathEscape(groupID)+"/members", map[string]string{"handle": handle}, nil)
}

// RemoveGroupMember retire quelqu'un (administrateur), ou vous-même.
func (c *Client) RemoveGroupMember(ctx context.Context, groupID, handle string) error {
	return c.do(ctx, http.MethodDelete, "/v1/groups/"+url.PathEscape(groupID)+"/members/"+url.PathEscape(handle), nil, nil)
}
