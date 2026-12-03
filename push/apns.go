package push

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"sync"
	"time"
)

// ErrTokenInvalid : Apple ou Google ne connaissent plus ce jeton (app
// désinstallée, jeton expiré). Oubliez-le. ErrVoIPTokenInvalid : de même pour
// le jeton PushKit d'un iPhone.
var (
	ErrTokenInvalid     = errors.New("push token no longer valid")
	ErrVoIPTokenInvalid = errors.New("voip token no longer valid")
)

// APNsConfig : votre clé d'authentification Apple (Certificates, Identifiers &
// Profiles → Keys → « Apple Push Notifications service »).
type APNsConfig struct {
	// La clé .p8 : son chemin, ou son contenu PEM.
	KeyFile string
	Key     []byte
	KeyID   string
	TeamID  string
	// L'identifiant de votre app. Les push VoIP partent sur BundleID + ".voip".
	BundleID string
	// Faux : une app installée depuis Xcode (sandbox). Vrai : TestFlight, App Store.
	Production bool
	// Le son d'une sonnerie envoyée en notification ordinaire (sans jeton
	// VoIP) : un fichier de votre app, 30 s au plus. « default » sinon.
	RingSound string
	// CriticalAlerts : votre app a l'autorisation « Critical Alerts » d'Apple
	// (com.apple.developer.usernotifications.critical-alerts). Un message
	// urgent passe alors même téléphone en silencieux. Sans elle, il est
	// « time-sensitive » : il traverse les modes Concentration.
	CriticalAlerts bool
	// Endpoint remplace le serveur d'Apple : un proxy, ou les tests.
	Endpoint string
}

// APNs envoie aux iPhone, authentifié par la clé .p8 (jeton JWT ES256).
type APNs struct {
	keyID, teamID, topic, host, ringSound string
	critical                              bool
	key                                   *ecdsa.PrivateKey
	client                                *http.Client

	mu    sync.Mutex
	jwt   string
	jwtAt time.Time
}

// Apple refuse un jeton de plus d'une heure, et un jeton renouvelé plus d'une
// fois toutes les vingt minutes.
const apnsJWTLifetime = 40 * time.Minute

func NewAPNs(cfg APNsConfig) (*APNs, error) {
	raw := cfg.Key
	if len(raw) == 0 {
		var err error
		if raw, err = os.ReadFile(cfg.KeyFile); err != nil {
			return nil, fmt.Errorf("apns key: %w", err)
		}
	}
	block, _ := pem.Decode(raw)
	if block == nil {
		return nil, errors.New("apns key: not a PEM file")
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("apns key: %w", err)
	}
	key, ok := parsed.(*ecdsa.PrivateKey)
	if !ok {
		return nil, errors.New("apns key: not an EC key")
	}
	if cfg.KeyID == "" || cfg.TeamID == "" || cfg.BundleID == "" {
		return nil, errors.New("apns: KeyID, TeamID and BundleID are required")
	}
	host := cfg.Endpoint
	if host == "" {
		host = "https://api.sandbox.push.apple.com"
		if cfg.Production {
			host = "https://api.push.apple.com"
		}
	}
	sound := cfg.RingSound
	if sound == "" {
		sound = "default"
	}
	return &APNs{
		keyID: cfg.KeyID, teamID: cfg.TeamID, topic: cfg.BundleID, host: host, ringSound: sound, critical: cfg.CriticalAlerts, key: key,
		// APNs ne parle que HTTP/2.
		client: &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{ForceAttemptHTTP2: true}},
	}, nil
}

// Send envoie une notification ordinaire (alerte, ou silencieuse pour taire
// une sonnerie).
func (a *APNs) Send(ctx context.Context, deviceToken string, n Notification) error {
	payload, headers := a.render(n)
	return a.post(ctx, deviceToken, a.topic, payload, headers, ErrTokenInvalid)
}

// SendVoIP fait sonner un iPhone par PushKit. L'app doit présenter l'appel à
// CallKit dès réception : le corps porte tout ce qu'il faut pour cela.
func (a *APNs) SendVoIP(ctx context.Context, voipToken string, n Notification) error {
	payload := map[string]any{}
	for k, v := range n.Data {
		payload[k] = v
	}
	headers := map[string]string{
		"apns-push-type":  "voip",
		"apns-priority":   "10",
		"apns-expiration": strconv.FormatInt(time.Now().Add(RingTTL).Unix(), 10),
	}
	return a.post(ctx, voipToken, a.topic+".voip", payload, headers, ErrVoIPTokenInvalid)
}

func (a *APNs) post(ctx context.Context, deviceToken, topic string, payload map[string]any, headers map[string]string, invalid error) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	bearer, err := a.token()
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.host+"/3/device/"+deviceToken, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("authorization", "bearer "+bearer)
	req.Header.Set("apns-topic", topic)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := a.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusOK {
		return nil
	}
	var reason struct {
		Reason string `json:"reason"`
	}
	_ = json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&reason)
	switch reason.Reason {
	case "Unregistered", "BadDeviceToken", "DeviceTokenNotForTopic":
		return fmt.Errorf("apns %s: %w", reason.Reason, invalid)
	}
	return fmt.Errorf("apns %s: %s", resp.Status, reason.Reason)
}

// render donne le corps et les en-têtes APNs d'une notification ordinaire.
//
// La sonnerie et ce qui la remplace partagent un apns-collapse-id, l'appel :
// iOS s'en sert aussi comme identifiant de la notification livrée, ce qui
// permet à l'app de la retirer quand l'appel est pris ailleurs.
func (a *APNs) render(n Notification) (map[string]any, map[string]string) {
	payload := map[string]any{}
	for k, v := range n.Data {
		payload[k] = v
	}
	headers := map[string]string{}
	switch n.Kind {
	case Ring:
		payload["aps"] = map[string]any{
			"alert":              map[string]string{"title": n.Title, "body": n.Body},
			"sound":              a.ringSound,
			"interruption-level": "time-sensitive",
			"category":           "CALL",
			"thread-id":          "calls",
		}
		headers["apns-push-type"] = "alert"
		headers["apns-priority"] = "10"
		headers["apns-collapse-id"] = n.CallID
		headers["apns-expiration"] = strconv.FormatInt(time.Now().Add(RingTTL).Unix(), 10)
	case Missed:
		payload["aps"] = map[string]any{
			"alert":     map[string]string{"title": n.Title, "body": n.Body},
			"thread-id": "calls",
		}
		headers["apns-push-type"] = "alert"
		headers["apns-priority"] = "10"
		headers["apns-collapse-id"] = n.CallID
	case StopRing:
		// Silencieuse : réveille l'app le temps de retirer la sonnerie affichée.
		payload["aps"] = map[string]any{"content-available": 1}
		headers["apns-push-type"] = "background"
		headers["apns-priority"] = "5"
		headers["apns-expiration"] = strconv.FormatInt(time.Now().Add(RingTTL).Unix(), 10)
	case Message:
		aps := map[string]any{
			"alert":     map[string]string{"title": n.Title, "body": n.Body},
			"sound":     "default",
			"thread-id": n.ConversationID,
		}
		if n.Urgent {
			aps["interruption-level"] = "time-sensitive"
			if a.critical {
				aps["interruption-level"] = "critical"
				aps["sound"] = map[string]any{"critical": 1, "name": "default", "volume": 1.0}
			}
		}
		payload["aps"] = aps
		headers["apns-push-type"] = "alert"
		headers["apns-priority"] = "10"
	}
	return payload, headers
}

func (a *APNs) token() (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.jwt != "" && time.Since(a.jwtAt) < apnsJWTLifetime {
		return a.jwt, nil
	}
	now := time.Now()
	signing := b64json(map[string]string{"alg": "ES256", "kid": a.keyID}) + "." +
		b64json(map[string]any{"iss": a.teamID, "iat": now.Unix()})
	digest := sha256.Sum256([]byte(signing))
	r, s, err := ecdsa.Sign(rand.Reader, a.key, digest[:])
	if err != nil {
		return "", err
	}
	// JWS ES256 : r et s bout à bout, 32 octets chacun.
	sig := make([]byte, 64)
	r.FillBytes(sig[:32])
	s.FillBytes(sig[32:])
	a.jwt = signing + "." + base64.RawURLEncoding.EncodeToString(sig)
	a.jwtAt = now
	return a.jwt, nil
}

func b64json(v any) string {
	b, _ := json.Marshal(v)
	return base64.RawURLEncoding.EncodeToString(b)
}
