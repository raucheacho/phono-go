package push

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	phono "github.com/raucheacho/phono-go"
)

// Device : un appareil de votre app, tel qu'elle vous l'a enregistré.
type Device struct {
	// "ios" ou "android".
	Platform string
	// APNs (iPhone) ou FCM (Android) : messages, appel manqué, et sur Android
	// la sonnerie.
	Token string
	// PushKit (iPhone) : fait sonner un appel par CallKit, app fermée.
	VoIPToken string
}

// Devices : là où vous gardez les appareils de vos utilisateurs — votre base.
// Phono ne les connaît pas.
type Devices interface {
	// Devices rend les appareils d'une identité Phono (son id).
	Devices(ctx context.Context, identityID string) ([]Device, error)
	// Forget : Apple ou Google ne connaissent plus ce jeton. Effacez-le.
	Forget(ctx context.Context, identityID, token string) error
}

// Config : vos clés. Un fournisseur absent laisse ses appareils sans push.
type Config struct {
	APNs   *APNsConfig
	FCM    *FCMConfig
	Logger *slog.Logger
}

// Pusher envoie les notifications de votre app.
type Pusher struct {
	apns   *APNs
	fcm    *FCM
	logger *slog.Logger
}

func New(cfg Config) (*Pusher, error) {
	p := &Pusher{logger: cfg.Logger}
	if p.logger == nil {
		p.logger = slog.Default()
	}
	var err error
	if cfg.APNs != nil {
		if p.apns, err = NewAPNs(*cfg.APNs); err != nil {
			return nil, err
		}
	}
	if cfg.FCM != nil {
		if p.fcm, err = NewFCM(*cfg.FCM); err != nil {
			return nil, err
		}
	}
	if p.apns == nil && p.fcm == nil {
		return nil, errors.New("push: configure APNs, FCM, or both")
	}
	return p, nil
}

// Result : ce qu'un envoi a donné. Dead : les jetons à oublier.
type Result struct {
	Sent int
	Dead []string
	Errs []error
}

// Notify envoie ce que veut dire un événement aux appareils d'une identité.
func (p *Pusher) Notify(ctx context.Context, ev phono.Event, identityID string, devices []Device) Result {
	var res Result
	n, ok := Build(ev, identityID)
	if !ok {
		return res
	}
	for _, d := range devices {
		token, err := p.send(ctx, d, n)
		switch {
		case token == "":
		case errors.Is(err, ErrTokenInvalid), errors.Is(err, ErrVoIPTokenInvalid):
			res.Dead = append(res.Dead, token)
		case err != nil:
			res.Errs = append(res.Errs, err)
		default:
			res.Sent++
		}
	}
	return res
}

// send choisit le canal : sur iPhone, une sonnerie part en VoIP si l'app en a
// le jeton (CallKit), sinon en alerte ; le reste en alerte. Sur Android, tout
// part par FCM. Rend le jeton utilisé, vide si rien n'est parti.
func (p *Pusher) send(ctx context.Context, d Device, n Notification) (string, error) {
	switch d.Platform {
	case "ios":
		if p.apns == nil {
			return "", nil
		}
		if n.Kind == Ring && d.VoIPToken != "" {
			return d.VoIPToken, p.apns.SendVoIP(ctx, d.VoIPToken, n)
		}
		if d.Token == "" {
			return "", nil
		}
		return d.Token, p.apns.Send(ctx, d.Token, n)
	case "android":
		if p.fcm == nil || d.Token == "" {
			return "", nil
		}
		return d.Token, p.fcm.Send(ctx, d.Token, n)
	}
	return "", nil
}

// Dispatch : un événement, à toutes les identités qu'il concerne.
func (p *Pusher) Dispatch(ctx context.Context, ev phono.Event, store Devices) {
	for _, id := range Recipients(ev) {
		devices, err := store.Devices(ctx, id)
		if err != nil {
			p.logger.Warn("push: devices", "identity", id, "error", err)
			continue
		}
		res := p.Notify(ctx, ev, id, devices)
		for _, token := range res.Dead {
			if err := store.Forget(ctx, id, token); err != nil {
				p.logger.Warn("push: forget", "identity", id, "error", err)
			}
		}
		for _, err := range res.Errs {
			p.logger.Warn("push: send", "identity", id, "event", ev.Type, "error", err)
		}
	}
}

// Webhook : le point de réception à monter dans votre serveur. Il vérifie la
// signature, et envoie les push de chaque événement. Déclarez son URL dans
// le dashboard développeur (Webhooks), avec le secret qu'il vous donne.
func (p *Pusher) Webhook(secret string, store Devices) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ev, err := phono.ParseWebhook(r, secret)
		if errors.Is(err, phono.ErrBadSignature) {
			http.Error(w, "bad signature", http.StatusUnauthorized)
			return
		}
		if err != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		// Une sonnerie n'attend pas : envoyée avant de répondre, dans le délai
		// du webhook.
		ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
		defer cancel()
		p.Dispatch(ctx, ev, store)
		w.WriteHeader(http.StatusNoContent)
	})
}
