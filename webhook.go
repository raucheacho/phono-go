package phono

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
)

// SignatureHeader porte la signature d'un webhook Phono : « sha256=<hex> »,
// HMAC-SHA256 du corps brut avec le secret du webhook.
const SignatureHeader = "X-Phono-Signature"

var ErrBadSignature = errors.New("phono: bad webhook signature")

// VerifySignature vérifie, en temps constant, la signature d'un corps reçu.
func VerifySignature(secret, body []byte, header string) bool {
	mac := hmac.New(sha256.New, secret)
	mac.Write(body)
	expected := "sha256=" + hex.EncodeToString(mac.Sum(nil))
	return hmac.Equal([]byte(expected), []byte(header))
}

// ParseWebhook lit une requête de webhook, vérifie sa signature et rend
// l'événement. Une signature fausse rend ErrBadSignature : répondez 401.
func ParseWebhook(r *http.Request, secret string) (Event, error) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		return Event{}, err
	}
	if !VerifySignature([]byte(secret), body, r.Header.Get(SignatureHeader)) {
		return Event{}, ErrBadSignature
	}
	var ev Event
	if err := json.Unmarshal(body, &ev); err != nil {
		return Event{}, err
	}
	return ev, nil
}
