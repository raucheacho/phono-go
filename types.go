package phono

import (
	"encoding/json"
	"time"
)

type Handle struct {
	ID          string `json:"id"`
	Handle      string `json:"handle"`
	DisplayName string `json:"display_name"`
	// "human" ou "agent" — pour l'affichage seulement.
	Kind string `json:"kind"`
	// Ce qu'est cet identifiant pour vous (Relation*) : présent au retour de
	// Lookup, pour savoir s'il faut d'abord demander le contact.
	Relation string `json:"relation,omitempty"`
	// La photo de profil, s'il y en a une : AvatarURL la rend en adresse.
	AvatarID string `json:"avatar_id,omitempty"`
}

// Les relations. Hors de son organisation, on n'écrit et on n'appelle qu'un
// contact : une demande, que l'autre accepte.
const (
	RelationTeam     = "team"     // même organisation : on se joint librement
	RelationContact  = "contact"  // accord des deux côtés
	RelationOutgoing = "outgoing" // demande envoyée, sans réponse
	RelationIncoming = "incoming" // demande reçue
	RelationBlocked  = "blocked"  // vous l'avez bloqué
	RelationNone     = "none"
)

// ContactRequest : une demande de contact, reçue ou envoyée — ou un
// identifiant bloqué, dans Blocked.
type ContactRequest struct {
	Handle
	Note      *string   `json:"note,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

// Contact : quelqu'un qu'on peut joindre. LastAt n'est présent que dans
// Contacts.Recent.
type Contact struct {
	Handle
	LastAt *time.Time `json:"last_at,omitempty"`
}

// Contacts : qui cet identifiant peut joindre, et qui l'a joint.
type Contacts struct {
	// Team : son organisation ; on s'y joint librement.
	Team []Contact `json:"team"`
	// Contacts : hors de l'organisation, les contacts acceptés des deux côtés.
	Contacts []Contact `json:"contacts"`
	// Recent : les derniers correspondants (appels, messages), clients et
	// visiteurs compris, du plus récent au plus ancien.
	Recent []Contact `json:"recent"`
}

type ContactRequests struct {
	Incoming []ContactRequest `json:"incoming"`
	Outgoing []ContactRequest `json:"outgoing"`
}

// ContactEvent : les données de contact.requested (From, Note) et de
// contact.accepted (By).
type ContactEvent struct {
	From      *Handle `json:"from,omitempty"`
	By        *Handle `json:"by,omitempty"`
	Note      *string `json:"note,omitempty"`
	Recipient Handle  `json:"recipient"`
}

// ChannelInviteEvent est la charge de channel.invited.
type ChannelInviteEvent struct {
	Channel struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"channel"`
	From      Handle `json:"from"`
	Recipient Handle `json:"recipient"`
}

type Me struct {
	Handle Handle `json:"handle"`
	Org    struct {
		ID   string `json:"id"`
		Slug string `json:"slug"`
		Name string `json:"name"`
		// Kind : "company" (transcription comprise) ou "personal".
		Kind        string `json:"kind"`
		RecordCalls bool   `json:"record_calls"`
	} `json:"org"`
}

const (
	MessageText     = "text"
	MessageVoice    = "voice"
	MessageImage    = "image"
	MessageFile     = "file"
	MessageLocation = "location"
	// Une ligne écrite par Phono (un transfert), jamais par un participant.
	MessageSystem = "system"
)

type Message struct {
	ID             string     `json:"id"`
	ConversationID string     `json:"conversation_id"`
	SenderID       string     `json:"sender_id"`
	Kind           string     `json:"kind"`
	Body           string     `json:"body"`
	MediaID        *string    `json:"media_id,omitempty"`
	DurationMs     *int       `json:"duration_ms,omitempty"`
	Transcript     *string    `json:"transcript,omitempty"`
	CreatedAt      time.Time  `json:"created_at"`
	ReadAt         *time.Time `json:"read_at,omitempty"`
	// Les réactions, une par personne.
	Reactions []Reaction `json:"reactions,omitempty"`
	// La forme d'onde d'un vocal : des niveaux de 0 à 100.
	Waveform []int `json:"waveform,omitempty"`
	// Le message auquel celui-ci répond, en résumé.
	ReplyTo *MessageRef `json:"reply_to,omitempty"`
	// Une image ou un fichier (Media le télécharge).
	Attachment *Attachment `json:"attachment,omitempty"`
	// Une position partagée.
	Location    *Location  `json:"location,omitempty"`
	DeliveredAt *time.Time `json:"delivered_at,omitempty"`
	EditedAt    *time.Time `json:"edited_at,omitempty"`
	// Supprimé pour tout le monde : il n'en reste que l'auteur et la date.
	DeletedAt *time.Time `json:"deleted_at,omitempty"`
	// Urgent : il passe la sourdine et réveille le téléphone.
	Urgent bool `json:"urgent,omitempty"`
}

// MessageRef : un message cité, en résumé.
type MessageRef struct {
	ID       string `json:"id"`
	SenderID string `json:"sender_id"`
	Kind     string `json:"kind"`
	Body     string `json:"body"`
	Deleted  bool   `json:"deleted,omitempty"`
}

// Attachment : le fichier d'un message image ou file.
type Attachment struct {
	ContentType string `json:"content_type"`
	Filename    string `json:"filename,omitempty"`
	SizeBytes   int64  `json:"size_bytes"`
	Width       int    `json:"width,omitempty"`
	Height      int    `json:"height,omitempty"`
}

// Location : un point, et un nom s'il y en a un.
type Location struct {
	Lat   float64 `json:"lat"`
	Lng   float64 `json:"lng"`
	Label string  `json:"label,omitempty"`
}

// Reaction : un emoji posé sur un message.
type Reaction struct {
	HandleID string `json:"handle_id"`
	Emoji    string `json:"emoji"`
}

// Ce que l'on fait dans une conversation (SetActivity, EventConversationActivity).
const (
	ActivityTyping    = "typing"
	ActivityRecording = "recording"
	ActivityIdle      = "idle"
)

// ReactionEvent est la charge de message.reacted. Emoji vide : la réaction de
// Reactor a été retirée. Reactions : toutes celles du message, à jour.
type ReactionEvent struct {
	MessageID      string     `json:"message_id"`
	ConversationID string     `json:"conversation_id"`
	Reactor        Handle     `json:"reactor"`
	Emoji          string     `json:"emoji"`
	Reactions      []Reaction `json:"reactions"`
}

// ActivityEvent est la charge de conversation.activity : From écrit, enregistre
// un vocal, ou plus rien. Sans nouvelle après quelques secondes, considérez
// qu'il a arrêté.
type ActivityEvent struct {
	From  Handle `json:"from"`
	State string `json:"state"`
}

// Text est ce qu'un agent lit d'un message : le texte, ou la transcription
// d'un vocal (vide tant qu'elle n'est pas prête).
func (m Message) Text() string {
	if m.Kind == MessageVoice {
		if m.Transcript != nil {
			return *m.Transcript
		}
		return ""
	}
	return m.Body
}

type Conversation struct {
	ID string `json:"id"`
	// "direct" (Peer) ou "group" (Group).
	Kind          string     `json:"kind"`
	Peer          Handle     `json:"peer"`
	Group         *GroupRef  `json:"group,omitempty"`
	LastMessage   *Message   `json:"last_message,omitempty"`
	Unread        int        `json:"unread"`
	LastMessageAt time.Time  `json:"last_message_at"`
	MutedUntil    *time.Time `json:"muted_until,omitempty"`
	Archived      bool       `json:"archived"`
}

const (
	CallRinging = "ringing"
	CallActive  = "active"
	CallEnded   = "ended"

	PartInvited  = "invited"
	PartJoined   = "joined"
	PartLeft     = "left"
	PartDeclined = "declined"
	PartMissed   = "missed"
)

type Participant struct {
	Handle           Handle     `json:"handle"`
	State            string     `json:"state"`
	RecordingMediaID *string    `json:"recording_media_id,omitempty"`
	JoinedAt         *time.Time `json:"joined_at,omitempty"`
	LeftAt           *time.Time `json:"left_at,omitempty"`
}

// TranscriptLine est une réplique d'un appel enregistré.
type TranscriptLine struct {
	Speaker  string `json:"speaker"`
	HandleID string `json:"handle_id"`
	StartMs  int    `json:"start_ms"`
	EndMs    int    `json:"end_ms"`
	Text     string `json:"text"`
}

type Call struct {
	ID           string           `json:"id"`
	InitiatedBy  Handle           `json:"initiated_by"`
	Status       string           `json:"status"`
	EndReason    *string          `json:"end_reason,omitempty"`
	Recorded     bool             `json:"recorded"`
	Transcript   []TranscriptLine `json:"transcript,omitempty"`
	CreatedAt    time.Time        `json:"created_at"`
	AnsweredAt   *time.Time       `json:"answered_at,omitempty"`
	EndedAt      *time.Time       `json:"ended_at,omitempty"`
	Participants []Participant    `json:"participants"`

	// Audio est présent quand ce client est dans l'appel : à la création d'un
	// appel normal, et au décroché.
	Audio *AudioCredentials `json:"-"`
}

// Participant renvoie la ligne d'un identifiant (par id ou par nom).
func (c *Call) Participant(handle string) (Participant, bool) {
	for _, p := range c.Participants {
		if p.Handle.ID == handle || p.Handle.Handle == handle {
			return p, true
		}
	}
	return Participant{}, false
}

// AudioCredentials : de quoi rejoindre le sujet audio d'un appel sur Konet.
type AudioCredentials struct {
	URL        string    `json:"url"`
	Token      string    `json:"token"`
	Topic      string    `json:"topic"`
	BinaryMode string    `json:"binary_mode"`
	Event      string    `json:"event"`
	ExpiresAt  time.Time `json:"expires_at"`
	// MediaURL : la passerelle PCM (WebSocket) de Phono, si elle est
	// déployée — pour les clients qui ne parlent pas Opus.
	MediaURL string `json:"media_url,omitempty"`
}

// Les types d'événements.
const (
	EventMessageCreated     = "message.created"
	EventMessageTranscribed = "message.transcribed"
	EventMessageRead        = "message.read"
	EventMessageReacted     = "message.reacted"
	EventMessageUpdated     = "message.updated"
	EventMessageDeleted     = "message.deleted"
	EventMessageDelivered   = "message.delivered"
	// Un collègue (ou un agent) vous a passé une conversation.
	EventConversationTransferred = "conversation.transferred"
	// Un groupe créé, renommé, ou dont les membres changent.
	EventGroupUpdated = "group.updated"
	// Éphémère : par le temps réel seulement (Listen, Events), jamais en webhook.
	EventConversationActivity = "conversation.activity"
	EventCallRinging          = "call.ringing"
	EventCallAnswered         = "call.answered"
	EventCallUpdated          = "call.updated"
	EventCallEnded            = "call.ended"
	EventCallTranscribed      = "call.transcribed"
	EventContactRequested     = "contact.requested"
	EventContactAccepted      = "contact.accepted"
	// Un compte personnel vous invite dans son canal de talkie : à accepter
	// (AcceptChannel) avant d'entendre quoi que ce soit.
	EventChannelInvited = "channel.invited"
)

// AllEvents liste ce que Listen écoute.
var AllEvents = []string{
	EventMessageCreated, EventMessageTranscribed, EventMessageRead, EventMessageReacted, EventConversationActivity,
	EventMessageUpdated, EventMessageDeleted, EventMessageDelivered, EventConversationTransferred, EventGroupUpdated,
	EventCallRinging, EventCallAnswered, EventCallUpdated, EventCallEnded, EventCallTranscribed,
	EventContactRequested, EventContactAccepted, EventChannelInvited,
}

// Event est l'enveloppe commune : Konet, webhooks, push.
type Event struct {
	ID        string          `json:"id"`
	Type      string          `json:"type"`
	CreatedAt time.Time       `json:"created_at"`
	Data      json.RawMessage `json:"data"`
}

// MessageEvent est la charge des événements message.*.
type MessageEvent struct {
	Message   Message `json:"message"`
	Sender    Handle  `json:"sender"`
	Recipient Handle  `json:"recipient"`
	// Le groupe, pour un message de groupe.
	Group *GroupRef `json:"group,omitempty"`
}

// Message décode un événement message.created / message.transcribed.
func (e Event) Message() (*MessageEvent, error) {
	var m MessageEvent
	return &m, json.Unmarshal(e.Data, &m)
}

// Contact décode un événement contact.*.
func (e Event) Contact() (*ContactEvent, error) {
	var c ContactEvent
	return &c, json.Unmarshal(e.Data, &c)
}

// ChannelInvite décode channel.invited.
func (e Event) ChannelInvite() (*ChannelInviteEvent, error) {
	var c ChannelInviteEvent
	return &c, json.Unmarshal(e.Data, &c)
}

// Call décode un événement call.*.
func (e Event) Call() (*Call, error) {
	var c Call
	return &c, json.Unmarshal(e.Data, &c)
}

// GroupRef : un groupe, en résumé.
type GroupRef struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}
