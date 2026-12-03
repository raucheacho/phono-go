package phono

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// Construire sur Phono : avec une clé serveur (phs_…), le backend d'un
// développeur crée les identités de ses utilisateurs, délivre à leurs apps des
// jetons clients ou d'appareil, dépose ses clés de notification, et agit au
// nom de n'importe lequel d'entre eux.
//
//	server := phono.New(url, os.Getenv("PHONO_SERVER_KEY"))
//	alice, _ := server.CreateIdentity(ctx, phono.NewIdentity{DisplayName: "Alice", ExternalID: "user_42"})
//	tok, _ := server.ClientToken(ctx, "user_42", time.Hour)   // à remettre à son app
//	server.As("user_42").SendText(ctx, "support.acme", "Bonjour")

// Identity : un utilisateur de votre application, vu de votre backend.
type Identity struct {
	ID          string     `json:"id"`
	Handle      string     `json:"handle"`
	DisplayName string     `json:"display_name"`
	Kind        string     `json:"kind"`
	ExternalID  *string    `json:"external_id,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
	DisabledAt  *time.Time `json:"disabled_at,omitempty"`
}

// NewIdentity : Name est la partie locale (« alice » devient alice.acme) ;
// vide, Phono en tire une. Kind : "human" (défaut) ou "agent".
type NewIdentity struct {
	Name        string `json:"name,omitempty"`
	DisplayName string `json:"display_name"`
	Kind        string `json:"kind,omitempty"`
	ExternalID  string `json:"external_id,omitempty"`
}

// ClientToken : un jeton court (pht_…) pour l'app web ou mobile d'un utilisateur.
type ClientToken struct {
	Token     string    `json:"token"`
	ExpiresAt time.Time `json:"expires_at"`
	Identity  Identity  `json:"identity"`
}

// DeviceToken : un jeton d'appareil (phd_…), sans expiration, pour une app
// mobile qui doit sonner app fermée.
type DeviceToken struct {
	Token  string `json:"token"`
	Device Device `json:"device"`
}

type Device struct {
	ID        string     `json:"id"`
	Name      string     `json:"name"`
	Platform  string     `json:"platform"`
	CreatedAt time.Time  `json:"created_at"`
	LastSeen  *time.Time `json:"last_seen_at,omitempty"`
}

// As rend un client qui agit au nom d'une identité (son id, son identifiant
// ou votre external_id). Réservé aux clés serveur.
func (c *Client) As(identity string) *Client {
	cp := *c
	cp.identity = identity
	return &cp
}

func (c *Client) CreateIdentity(ctx context.Context, in NewIdentity) (*Identity, error) {
	var id Identity
	return &id, c.do(ctx, http.MethodPost, "/v1/identities", in, &id)
}

func (c *Client) Identities(ctx context.Context, limit int) ([]Identity, error) {
	var out []Identity
	path := "/v1/identities"
	if limit > 0 {
		path += "?limit=" + strconv.Itoa(limit)
	}
	return out, c.do(ctx, http.MethodGet, path, nil, &out)
}

// Identity retrouve une identité par son id, son identifiant ou votre external_id.
func (c *Client) Identity(ctx context.Context, ref string) (*Identity, error) {
	var id Identity
	return &id, c.do(ctx, http.MethodGet, "/v1/identities/"+url.PathEscape(ref), nil, &id)
}

func (c *Client) RenameIdentity(ctx context.Context, ref, displayName string) (*Identity, error) {
	var id Identity
	return &id, c.do(ctx, http.MethodPatch, "/v1/identities/"+url.PathEscape(ref),
		map[string]string{"display_name": displayName}, &id)
}

// DisableIdentity coupe aussitôt tous ses jetons ; EnableIdentity la rouvre.
func (c *Client) DisableIdentity(ctx context.Context, ref string) (*Identity, error) {
	return c.setDisabled(ctx, ref, true)
}

func (c *Client) EnableIdentity(ctx context.Context, ref string) (*Identity, error) {
	return c.setDisabled(ctx, ref, false)
}

func (c *Client) setDisabled(ctx context.Context, ref string, disabled bool) (*Identity, error) {
	var id Identity
	return &id, c.do(ctx, http.MethodPatch, "/v1/identities/"+url.PathEscape(ref),
		map[string]bool{"disabled": disabled}, &id)
}

// ClientToken délivre un jeton client, de 1 minute à 24 heures (0 : une heure).
func (c *Client) ClientToken(ctx context.Context, ref string, ttl time.Duration) (*ClientToken, error) {
	var body any
	if ttl > 0 {
		body = map[string]int{"ttl_seconds": int(ttl / time.Second)}
	}
	var t ClientToken
	return &t, c.do(ctx, http.MethodPost, "/v1/identities/"+url.PathEscape(ref)+"/tokens", body, &t)
}

// DeviceToken délivre un jeton d'appareil ; platform : "ios", "android" ou "web".
func (c *Client) DeviceToken(ctx context.Context, ref, name, platform string) (*DeviceToken, error) {
	var t DeviceToken
	return &t, c.do(ctx, http.MethodPost, "/v1/identities/"+url.PathEscape(ref)+"/devices",
		map[string]string{"name": name, "platform": platform}, &t)
}

func (c *Client) IdentityDevices(ctx context.Context, ref string) ([]Device, error) {
	var out []Device
	return out, c.do(ctx, http.MethodGet, "/v1/identities/"+url.PathEscape(ref)+"/devices", nil, &out)
}

func (c *Client) RevokeDevice(ctx context.Context, ref, deviceID string) error {
	return c.do(ctx, http.MethodDelete, "/v1/identities/"+url.PathEscape(ref)+"/devices/"+url.PathEscape(deviceID), nil, nil)
}

// --- les clés de notification --------------------------------------------------

// PushCredentials : ce que Phono garde de vos clés — jamais les secrets.
type PushCredentials struct {
	APNs *struct {
		KeyID      string `json:"key_id"`
		TeamID     string `json:"team_id"`
		BundleID   string `json:"bundle_id"`
		Production bool   `json:"production"`
	} `json:"apns"`
	FCM *struct {
		ProjectID string `json:"project_id"`
	} `json:"fcm"`
	UpdatedAt *time.Time `json:"updated_at,omitempty"`
}

// APNsKey : la clé .p8 d'Apple (son contenu), et l'identifiant de votre app.
type APNsKey struct {
	Key        []byte
	KeyID      string
	TeamID     string
	BundleID   string
	Production bool
}

func (c *Client) PushCredentials(ctx context.Context) (*PushCredentials, error) {
	var p PushCredentials
	return &p, c.do(ctx, http.MethodGet, "/v1/push-credentials", nil, &p)
}

// SetAPNs dépose votre clé Apple : vos utilisateurs iPhone sonnent app fermée.
func (c *Client) SetAPNs(ctx context.Context, k APNsKey) (*PushCredentials, error) {
	var p PushCredentials
	return &p, c.do(ctx, http.MethodPut, "/v1/push-credentials/apns", map[string]any{
		"key": string(k.Key), "key_id": k.KeyID, "team_id": k.TeamID, "bundle_id": k.BundleID, "production": k.Production,
	}, &p)
}

// SetFCM dépose le compte de service Firebase (le fichier JSON, tel quel).
func (c *Client) SetFCM(ctx context.Context, serviceAccount []byte) (*PushCredentials, error) {
	var p PushCredentials
	return &p, c.do(ctx, http.MethodPut, "/v1/push-credentials/fcm",
		map[string]json.RawMessage{"credentials": serviceAccount}, &p)
}

// ClearPushCredentials retire les clés d'Apple ("apns") ou de Google ("fcm").
func (c *Client) ClearPushCredentials(ctx context.Context, provider string) (*PushCredentials, error) {
	var p PushCredentials
	return &p, c.do(ctx, http.MethodDelete, "/v1/push-credentials/"+url.PathEscape(provider), nil, &p)
}
