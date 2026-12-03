package phono

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	konet "github.com/raucheacho/konet/sdk/go"
)

type realtimeCredentials struct {
	URL       string    `json:"url"`
	Token     string    `json:"token"`
	Topic     string    `json:"topic"`
	ExpiresAt time.Time `json:"expires_at"`
}

// Listen reçoit les événements de cet identifiant — un message, une sonnerie,
// la fin d'un appel — jusqu'à ce que ctx soit annulé.
//
// handler est appelé dans l'ordre d'arrivée, sur une seule goroutine : qu'il
// rende la main vite, et lance une goroutine pour un long travail (répondre à
// un appel, par exemple).
//
// Le jeton temps réel est renouvelé avant d'expirer, et la connexion rétablie
// après une coupure. Un événement survenu pendant une coupure n'est pas
// rejoué : pour une livraison garantie, utiliser un webhook, ou relire
// Conversations et Calls au retour.
func (c *Client) Listen(ctx context.Context, handler func(Event)) error {
	backoff := time.Second
	for {
		err := c.listenOnce(ctx, handler)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var apiErr *Error
		if errors.As(err, &apiErr) && apiErr.Status == http.StatusUnauthorized {
			// Clé révoquée : réessayer ne servirait à rien.
			return err
		}
		if err == nil {
			backoff = time.Second
			continue
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, 30*time.Second)
	}
}

// listenOnce tient une connexion jusqu'au renouvellement du jeton (nil), une
// panne (erreur) ou la fin de ctx.
func (c *Client) listenOnce(ctx context.Context, handler func(Event)) error {
	var creds realtimeCredentials
	if err := c.do(ctx, http.MethodGet, "/v1/realtime", nil, &creds); err != nil {
		return err
	}

	failed := make(chan struct{}, 1)
	kc := konet.New(creds.URL, creds.Token, konet.ClientOptions{
		OnStatus: func(s konet.Status) {
			if s.State == konet.StatusFailed {
				select {
				case failed <- struct{}{}:
				default:
				}
			}
		},
	})
	if err := kc.Connect(ctx); err != nil {
		return err
	}
	defer kc.Disconnect()

	events := make(chan Event, 64)
	ch := kc.Channel(creds.Topic)
	for _, typ := range AllEvents {
		ch.On(typ, func(payload interface{}) {
			raw, err := json.Marshal(payload)
			if err != nil {
				return
			}
			var ev Event
			if json.Unmarshal(raw, &ev) == nil {
				events <- ev
			}
		})
	}
	if err := ch.Subscribe(ctx); err != nil {
		return err
	}

	// Cinq minutes de marge : un jeton expiré n'empêche pas une connexion
	// ouverte de vivre, mais il empêche la reconnexion qui suivrait une coupure.
	renew := time.NewTimer(max(time.Until(creds.ExpiresAt)-5*time.Minute, 30*time.Second))
	defer renew.Stop()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-renew.C:
			return nil
		case <-failed:
			return errors.New("phono: realtime connection lost")
		case ev := <-events:
			handler(ev)
		}
	}
}
