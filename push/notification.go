// Package push envoie les notifications de votre app — sonnerie d'appel,
// message reçu — à partir des événements Phono, avec vos propres clés APNs et
// FCM.
//
// Phono ne garde aucune clé : vous créez les vôtres chez Apple et Google, et
// les branchez ici, dans votre backend. Le module fait le reste : vérifier le
// webhook, savoir qui prévenir, choisir VoIP ou alerte, signer, envoyer, et
// vous dire quels jetons oublier.
//
//	p, _ := push.New(push.Config{
//	    APNs: &push.APNsConfig{KeyFile: "AuthKey_ABC123.p8", KeyID: "ABC123", TeamID: "TEAM456", BundleID: "com.exemple.app"},
//	    FCM:  &push.FCMConfig{CredentialsFile: "service-account.json"},
//	})
//	http.Handle("/phono/webhook", p.Webhook(os.Getenv("PHONO_WEBHOOK_SECRET"), devices))
package push

import (
	"encoding/json"
	"time"

	phono "github.com/raucheacho/phono-go"
)

// Kind dit ce que le téléphone doit faire d'une notification.
type Kind int

const (
	// Ring fait sonner : un appel entrant.
	Ring Kind = iota
	// StopRing fait taire une sonnerie : l'appel a été pris ailleurs, ou s'est
	// fini. Silencieuse.
	StopRing
	// Missed remplace la sonnerie par « Appel manqué ».
	Missed
	// Message affiche un message reçu.
	Message
)

// RingTTL : au-delà, la sonnerie a expiré côté Phono. Une notification livrée
// plus tard ferait sonner pour rien.
const RingTTL = 45 * time.Second

// Notification est un événement mis en forme pour un téléphone.
type Notification struct {
	Kind  Kind
	Title string
	Body  string
	// CallID regroupe la sonnerie et ce qui la remplace (taire, manqué).
	CallID         string
	ConversationID string
	// Urgent : un message qui passe la sourdine et les modes Concentration.
	Urgent bool
	// Data part telle quelle vers l'app : c'est le contrat entre ce module et
	// le SDK client, qui s'en sert pour présenter l'appel ou ouvrir l'écran.
	Data map[string]string
}

// Build met en forme un événement pour une identité. Faux : rien à envoyer à
// cette identité pour cet événement.
func Build(ev phono.Event, identityID string) (Notification, bool) {
	switch ev.Type {
	case phono.EventCallRinging, phono.EventCallAnswered, phono.EventCallEnded:
		call, err := ev.Call()
		if err != nil || call.ID == "" {
			return Notification{}, false
		}
		n := Notification{
			Title:  call.InitiatedBy.DisplayName,
			CallID: call.ID,
			Data: map[string]string{
				"type":          ev.Type,
				"call_id":       call.ID,
				"caller_name":   call.InitiatedBy.DisplayName,
				"caller_handle": call.InitiatedBy.Handle,
			},
		}
		p, _ := call.Participant(identityID)
		switch {
		case ev.Type == phono.EventCallRinging:
			if p.State != phono.PartInvited {
				return Notification{}, false
			}
			n.Kind, n.Body = Ring, "Appel entrant"
		case ev.Type == phono.EventCallEnded && p.State == phono.PartMissed:
			n.Kind, n.Body = Missed, "Appel manqué"
			n.Data["missed"] = "1"
		default:
			n.Kind = StopRing
		}
		n.Data["title"], n.Data["body"] = n.Title, n.Body
		return n, true

	case phono.EventMessageCreated:
		m, err := ev.Message()
		if err != nil || m.Message.ID == "" || m.Recipient.ID != identityID {
			return Notification{}, false
		}
		body := previewBody(m.Message)
		title := m.Sender.DisplayName
		if m.Group != nil {
			// Dans un groupe : le groupe en titre, l'auteur devant le texte.
			title, body = m.Group.Title, m.Sender.DisplayName+" : "+body
		}
		urgent := ""
		if m.Message.Urgent {
			urgent = "1"
		}
		return Notification{
			Kind:           Message,
			Title:          title,
			Body:           body,
			ConversationID: m.Message.ConversationID,
			Urgent:         m.Message.Urgent,
			Data: map[string]string{
				"urgent":          urgent,
				"type":            ev.Type,
				"message_id":      m.Message.ID,
				"conversation_id": m.Message.ConversationID,
				"sender_handle":   m.Sender.Handle,
				"title":           title,
				"body":            body,
				"group_id":        groupID(m),
			},
		}, true

	case phono.EventChannelInvited:
		ci, err := ev.ChannelInvite()
		if err != nil || ci.Recipient.ID != identityID || ci.Channel.ID == "" {
			return Notification{}, false
		}
		body := "Vous invite au canal « " + ci.Channel.Name + " »"
		return Notification{
			Kind:  Message,
			Title: ci.From.DisplayName,
			Body:  body,
			Data: map[string]string{
				"type":        ev.Type,
				"channel_id":  ci.Channel.ID,
				"from_handle": ci.From.Handle,
				"title":       ci.From.DisplayName,
				"body":        body,
			},
		}, true

	case phono.EventContactRequested, phono.EventContactAccepted:
		ce, err := ev.Contact()
		if err != nil || ce.Recipient.ID != identityID {
			return Notification{}, false
		}
		who, body := ce.From, "Demande de contact"
		if ev.Type == phono.EventContactAccepted {
			who, body = ce.By, "A accepté votre demande de contact"
		} else if ce.Note != nil && *ce.Note != "" {
			body = "Demande de contact : " + *ce.Note
		}
		if who == nil {
			return Notification{}, false
		}
		return Notification{
			Kind:  Message,
			Title: who.DisplayName,
			Body:  body,
			Data: map[string]string{
				"type":           ev.Type,
				"contact_handle": who.Handle,
				"title":          who.DisplayName,
				"body":           body,
			},
		}, true
	}
	return Notification{}, false
}

// Recipients : les identités à prévenir d'un événement. La sonnerie va aux
// invités ; sa fin, à tous les participants (un appareil réveillé doit se
// taire) ; un message, à son destinataire.
func Recipients(ev phono.Event) []string {
	switch ev.Type {
	case phono.EventCallRinging, phono.EventCallAnswered, phono.EventCallEnded:
		call, err := ev.Call()
		if err != nil {
			return nil
		}
		var out []string
		for _, p := range call.Participants {
			if ev.Type != phono.EventCallRinging || p.State == phono.PartInvited {
				out = append(out, p.Handle.ID)
			}
		}
		return out
	case phono.EventMessageCreated, phono.EventContactRequested, phono.EventContactAccepted, phono.EventChannelInvited:
		var m struct {
			Recipient phono.Handle `json:"recipient"`
		}
		if json.Unmarshal(ev.Data, &m) != nil || m.Recipient.ID == "" {
			return nil
		}
		return []string{m.Recipient.ID}
	}
	return nil
}

// previewBody : ce que dit la notification d'un message, selon sa sorte.
func previewBody(m phono.Message) string {
	switch m.Kind {
	case phono.MessageVoice:
		return "Message vocal"
	case phono.MessageImage:
		if m.Body != "" {
			return "Photo · " + m.Body
		}
		return "Photo"
	case phono.MessageFile:
		if m.Attachment != nil && m.Attachment.Filename != "" {
			return "Document · " + m.Attachment.Filename
		}
		return "Document"
	case phono.MessageLocation:
		return "Position"
	}
	if m.Body == "" {
		return "Message"
	}
	return m.Body
}

// groupID : le groupe d'un message, "" pour une conversation à deux.
func groupID(m *phono.MessageEvent) string {
	if m.Group == nil {
		return ""
	}
	return m.Group.ID
}
