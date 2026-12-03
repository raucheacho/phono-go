package push

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
)

// FCMConfig : la clé de compte de service de votre projet Firebase (Paramètres
// du projet → Comptes de service → Générer une clé).
type FCMConfig struct {
	// Le JSON : son chemin, ou son contenu.
	CredentialsFile string
	Credentials     []byte
	// Endpoint remplace l'API de Firebase : un proxy, ou les tests.
	Endpoint string
}

// FCM envoie aux téléphones Android par l'API HTTP v1 (OAuth 2, assertion
// JWT RS256).
//
// Tout part en message de données, priorité haute : c'est l'app (son
// FirebaseMessagingService, ou le SDK client) qui affiche. Une notification
// FCM « toute faite » ne saurait ni sonner en boucle, ni s'afficher en plein
// écran sur un téléphone verrouillé.
type FCM struct {
	projectID, clientEmail, tokenURI, api string
	key                                   *rsa.PrivateKey
	client                                *http.Client

	mu        sync.Mutex
	access    string
	expiresAt time.Time
}

const fcmScope = "https://www.googleapis.com/auth/firebase.messaging"

func NewFCM(cfg FCMConfig) (*FCM, error) {
	raw := cfg.Credentials
	if len(raw) == 0 {
		var err error
		if raw, err = os.ReadFile(cfg.CredentialsFile); err != nil {
			return nil, fmt.Errorf("fcm credentials: %w", err)
		}
	}
	var sa struct {
		Type        string `json:"type"`
		ProjectID   string `json:"project_id"`
		ClientEmail string `json:"client_email"`
		PrivateKey  string `json:"private_key"`
		TokenURI    string `json:"token_uri"`
	}
	if err := json.Unmarshal(raw, &sa); err != nil {
		return nil, fmt.Errorf("fcm credentials: %w", err)
	}
	if sa.Type != "service_account" || sa.ProjectID == "" || sa.ClientEmail == "" {
		return nil, errors.New("fcm credentials: not a service account key")
	}
	block, _ := pem.Decode([]byte(sa.PrivateKey))
	if block == nil {
		return nil, errors.New("fcm credentials: private_key is not PEM")
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("fcm credentials: %w", err)
	}
	key, ok := parsed.(*rsa.PrivateKey)
	if !ok {
		return nil, errors.New("fcm credentials: not an RSA key")
	}
	if sa.TokenURI == "" {
		sa.TokenURI = "https://oauth2.googleapis.com/token"
	}
	api := cfg.Endpoint
	if api == "" {
		api = "https://fcm.googleapis.com"
	}
	return &FCM{
		projectID: sa.ProjectID, clientEmail: sa.ClientEmail, tokenURI: sa.TokenURI, api: api, key: key,
		client: &http.Client{Timeout: 10 * time.Second},
	}, nil
}

func (f *FCM) Send(ctx context.Context, deviceToken string, n Notification) error {
	android := map[string]any{"priority": "HIGH"}
	if n.Kind == Ring || n.Kind == StopRing {
		android["ttl"] = fmt.Sprintf("%ds", int(RingTTL.Seconds()))
	}
	if n.CallID != "" {
		// Une sonnerie pas encore livrée est remplacée par sa suite, au lieu
		// de sonner puis de se taire.
		android["collapse_key"] = n.CallID
	}
	body, err := json.Marshal(map[string]any{
		"message": map[string]any{"token": deviceToken, "data": n.Data, "android": android},
	})
	if err != nil {
		return err
	}
	access, err := f.accessToken(ctx)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		f.api+"/v1/projects/"+f.projectID+"/messages:send", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+access)
	req.Header.Set("Content-Type", "application/json")
	resp, err := f.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusOK {
		return nil
	}
	detail, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	// Un jeton désinstallé ou expiré : 404 UNREGISTERED. Un jeton mal formé :
	// 400 sur le champ message.token.
	if resp.StatusCode == http.StatusNotFound || strings.Contains(string(detail), "UNREGISTERED") ||
		strings.Contains(string(detail), "not a valid FCM registration token") {
		return fmt.Errorf("fcm unregistered: %w", ErrTokenInvalid)
	}
	return fmt.Errorf("fcm %s: %s", resp.Status, bytes.TrimSpace(detail))
}

// accessToken échange une assertion signée contre un jeton OAuth d'une heure,
// gardé jusqu'à cinq minutes de sa fin.
func (f *FCM) accessToken(ctx context.Context) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.access != "" && time.Until(f.expiresAt) > 5*time.Minute {
		return f.access, nil
	}
	now := time.Now()
	signing := b64json(map[string]string{"alg": "RS256", "typ": "JWT"}) + "." + b64json(map[string]any{
		"iss": f.clientEmail, "scope": fcmScope, "aud": f.tokenURI,
		"iat": now.Unix(), "exp": now.Add(time.Hour).Unix(),
	})
	digest := sha256.Sum256([]byte(signing))
	sig, err := rsa.SignPKCS1v15(rand.Reader, f.key, crypto.SHA256, digest[:])
	if err != nil {
		return "", err
	}
	form := url.Values{
		"grant_type": {"urn:ietf:params:oauth:grant-type:jwt-bearer"},
		"assertion":  {signing + "." + base64.RawURLEncoding.EncodeToString(sig)},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, f.tokenURI, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := f.client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	var out struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
		Error       string `json:"error_description"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(&out); err != nil {
		return "", fmt.Errorf("fcm oauth: %w", err)
	}
	if out.AccessToken == "" {
		return "", fmt.Errorf("fcm oauth %s: %s", resp.Status, out.Error)
	}
	f.access = out.AccessToken
	f.expiresAt = now.Add(time.Duration(out.ExpiresIn) * time.Second)
	return f.access, nil
}
