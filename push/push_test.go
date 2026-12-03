package push

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	phono "github.com/raucheacho/phono-go"
)

func callEvent(t *testing.T, typ, bobState string) phono.Event {
	t.Helper()
	data, _ := json.Marshal(map[string]any{
		"id":           "c1",
		"status":       "ringing",
		"initiated_by": map[string]string{"id": "alice", "handle": "alice.acme", "display_name": "Alice"},
		"participants": []map[string]any{
			{"handle": map[string]string{"id": "alice", "handle": "alice.acme"}, "state": "joined"},
			{"handle": map[string]string{"id": "bob", "handle": "bob.acme"}, "state": bobState},
		},
	})
	return phono.Event{ID: "evt_1", Type: typ, Data: data}
}

func messageEvent(t *testing.T) phono.Event {
	t.Helper()
	data, _ := json.Marshal(map[string]any{
		"message":   map[string]string{"id": "m1", "conversation_id": "conv", "kind": "text", "body": "Salut"},
		"sender":    map[string]string{"id": "alice", "handle": "alice.acme", "display_name": "Alice"},
		"recipient": map[string]string{"id": "bob", "handle": "bob.acme", "display_name": "Bob"},
	})
	return phono.Event{ID: "evt_2", Type: phono.EventMessageCreated, Data: data}
}

func TestBuildAndRecipients(t *testing.T) {
	ring := callEvent(t, phono.EventCallRinging, phono.PartInvited)
	if got := Recipients(ring); len(got) != 1 || got[0] != "bob" {
		t.Fatalf("ring recipients = %v", got)
	}
	if n, ok := Build(ring, "bob"); !ok || n.Kind != Ring || n.Data["caller_name"] != "Alice" {
		t.Fatalf("ring = %+v", n)
	}
	// L'appelant ne se fait pas sonner lui-même.
	if _, ok := Build(ring, "alice"); ok {
		t.Fatal("caller must not ring")
	}

	ended := callEvent(t, phono.EventCallEnded, phono.PartMissed)
	if got := Recipients(ended); len(got) != 2 {
		t.Fatalf("ended recipients = %v", got)
	}
	if n, _ := Build(ended, "bob"); n.Kind != Missed {
		t.Fatalf("missed = %+v", n)
	}
	if n, _ := Build(ended, "alice"); n.Kind != StopRing {
		t.Fatalf("caller after end = %+v", n)
	}

	msg := messageEvent(t)
	if got := Recipients(msg); len(got) != 1 || got[0] != "bob" {
		t.Fatalf("message recipients = %v", got)
	}
	if _, ok := Build(msg, "alice"); ok {
		t.Fatal("the author is not notified of their own message")
	}
}

// fakes : un faux APNs et un faux FCM qui notent ce qu'ils reçoivent.
type fakes struct {
	mu   sync.Mutex
	apns []string // topic:token
	fcm  []string // token:type
}

func newFakes(t *testing.T) (*fakes, *Pusher, *ecdsa.PrivateKey) {
	t.Helper()
	f := &fakes{}
	apnsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
		f.mu.Lock()
		f.apns = append(f.apns, r.Header.Get("apns-topic")+":"+token)
		f.mu.Unlock()
		if token == "dead" {
			w.WriteHeader(http.StatusGone)
			_, _ = w.Write([]byte(`{"reason":"Unregistered"}`))
		}
	}))
	t.Cleanup(apnsSrv.Close)

	var fcmSrv *httptest.Server
	fcmSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" {
			_, _ = w.Write([]byte(`{"access_token":"at","expires_in":3600}`))
			return
		}
		var body struct {
			Message struct {
				Token string            `json:"token"`
				Data  map[string]string `json:"data"`
			} `json:"message"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		f.fcm = append(f.fcm, body.Message.Token+":"+body.Message.Data["type"])
		f.mu.Unlock()
	}))
	t.Cleanup(fcmSrv.Close)

	ecKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	ecDER, _ := x509.MarshalPKCS8PrivateKey(ecKey)
	rsaKey, _ := rsa.GenerateKey(rand.Reader, 2048)
	rsaDER, _ := x509.MarshalPKCS8PrivateKey(rsaKey)
	sa, _ := json.Marshal(map[string]string{
		"type": "service_account", "project_id": "p1", "client_email": "x@p1.iam.gserviceaccount.com",
		"private_key": string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: rsaDER})),
		"token_uri":   fcmSrv.URL + "/token",
	})

	p, err := New(Config{
		APNs: &APNsConfig{
			Key:   pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: ecDER}),
			KeyID: "KEY123", TeamID: "TEAM456", BundleID: "com.exemple.app", Endpoint: apnsSrv.URL,
		},
		FCM: &FCMConfig{Credentials: sa, Endpoint: fcmSrv.URL},
	})
	if err != nil {
		t.Fatal(err)
	}
	return f, p, ecKey
}

type memDevices struct {
	byIdentity map[string][]Device
	forgotten  []string
}

func (m *memDevices) Devices(_ context.Context, id string) ([]Device, error) {
	return m.byIdentity[id], nil
}

func (m *memDevices) Forget(_ context.Context, id, token string) error {
	m.forgotten = append(m.forgotten, id+":"+token)
	return nil
}

func sign(secret string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

func TestWebhookEndToEnd(t *testing.T) {
	f, p, _ := newFakes(t)
	store := &memDevices{byIdentity: map[string][]Device{
		"bob": {
			{Platform: "ios", Token: "apns-bob", VoIPToken: "voip-bob"},
			{Platform: "android", Token: "fcm-bob"},
			{Platform: "ios", VoIPToken: "dead"},
		},
	}}
	srv := httptest.NewServer(p.Webhook("whsec_test", store))
	defer srv.Close()

	post := func(ev phono.Event, sig string) int {
		body, _ := json.Marshal(ev)
		if sig == "" {
			sig = sign("whsec_test", body)
		}
		req, _ := http.NewRequest("POST", srv.URL, bytes.NewReader(body))
		req.Header.Set(phono.SignatureHeader, sig)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}

	if code := post(callEvent(t, phono.EventCallRinging, phono.PartInvited), "sha256=faux"); code != 401 {
		t.Fatalf("bad signature: %d", code)
	}

	// La sonnerie : VoIP sur iPhone, FCM sur Android ; le jeton mort est rendu.
	if code := post(callEvent(t, phono.EventCallRinging, phono.PartInvited), ""); code != 204 {
		t.Fatalf("ringing: %d", code)
	}
	wantAPNs := []string{"com.exemple.app.voip:voip-bob", "com.exemple.app.voip:dead"}
	if strings.Join(f.apns, ",") != strings.Join(wantAPNs, ",") || strings.Join(f.fcm, ",") != "fcm-bob:call.ringing" {
		t.Fatalf("ring sent apns=%v fcm=%v", f.apns, f.fcm)
	}
	if strings.Join(store.forgotten, ",") != "bob:dead" {
		t.Fatalf("forgotten = %v", store.forgotten)
	}

	// Un message : une alerte ordinaire, au destinataire seulement.
	f.apns, f.fcm = nil, nil
	post(messageEvent(t), "")
	if strings.Join(f.apns, ",") != "com.exemple.app:apns-bob" || strings.Join(f.fcm, ",") != "fcm-bob:message.created" {
		t.Fatalf("message sent apns=%v fcm=%v", f.apns, f.fcm)
	}
}

func TestAPNsJWT(t *testing.T) {
	_, p, key := newFakes(t)
	raw, err := p.apns.token()
	if err != nil {
		t.Fatal(err)
	}
	parts := strings.Split(raw, ".")
	sig, _ := base64.RawURLEncoding.DecodeString(parts[2])
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if !ecdsa.Verify(&key.PublicKey, digest[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])) {
		t.Fatal("jwt signature does not verify")
	}
	claims, _ := base64.RawURLEncoding.DecodeString(parts[1])
	if !strings.Contains(string(claims), `"iss":"TEAM456"`) {
		t.Fatalf("claims = %s", claims)
	}
}

func TestContactNotifications(t *testing.T) {
	event := func(typ string, data any) phono.Event {
		raw, _ := json.Marshal(data)
		return phono.Event{ID: "evt", Type: typ, Data: raw}
	}
	alice := phono.Handle{ID: "a", Handle: "alice", DisplayName: "Alice"}
	bob := phono.Handle{ID: "b", Handle: "bob", DisplayName: "Bob"}
	note := "on s'est vus au salon"

	req := event(phono.EventContactRequested, map[string]any{"from": alice, "note": note, "recipient": bob})
	if got := Recipients(req); len(got) != 1 || got[0] != "b" {
		t.Fatalf("recipients = %v", got)
	}
	n, ok := Build(req, "b")
	if !ok || n.Kind != Message || n.Title != "Alice" || n.Body != "Demande de contact : "+note ||
		n.Data["contact_handle"] != "alice" || n.Data["type"] != phono.EventContactRequested {
		t.Fatalf("request notification = %+v", n)
	}
	// Seul le destinataire est prévenu.
	if _, ok := Build(req, "a"); ok {
		t.Fatal("the requester was notified of their own request")
	}

	acc := event(phono.EventContactAccepted, map[string]any{"by": bob, "recipient": alice})
	n, ok = Build(acc, "a")
	if !ok || n.Title != "Bob" || n.Data["contact_handle"] != "bob" {
		t.Fatalf("accepted notification = %+v", n)
	}
}

func TestChannelInviteNotification(t *testing.T) {
	alice := phono.Handle{ID: "a", Handle: "alice", DisplayName: "Alice"}
	bob := phono.Handle{ID: "b", Handle: "bob", DisplayName: "Bob"}
	raw, _ := json.Marshal(map[string]any{
		"channel": map[string]any{"id": "c1", "name": "Famille"}, "from": alice, "recipient": bob,
	})
	ev := phono.Event{ID: "evt", Type: phono.EventChannelInvited, Data: raw}
	if got := Recipients(ev); len(got) != 1 || got[0] != "b" {
		t.Fatalf("recipients = %v", got)
	}
	n, ok := Build(ev, "b")
	if !ok || n.Title != "Alice" || n.Body != "Vous invite au canal « Famille »" || n.Data["channel_id"] != "c1" {
		t.Fatalf("notification = %+v", n)
	}
	if _, ok := Build(ev, "a"); ok {
		t.Fatal("the inviter was notified")
	}
}

// Un message urgent traverse les modes Concentration ; en alerte critique si
// l'app en a l'autorisation.
func TestUrgentMessage(t *testing.T) {
	data, _ := json.Marshal(map[string]any{
		"message":   map[string]any{"id": "m1", "conversation_id": "conv", "kind": "text", "body": "Évacuez le hall B", "urgent": true},
		"sender":    map[string]string{"id": "alice", "handle": "alice.acme", "display_name": "Alice"},
		"recipient": map[string]string{"id": "bob", "handle": "bob.acme", "display_name": "Bob"},
	})
	n, ok := Build(phono.Event{ID: "e", Type: phono.EventMessageCreated, Data: data}, "bob")
	if !ok || !n.Urgent || n.Data["urgent"] != "1" {
		t.Fatalf("notification = %+v", n)
	}
	aps := func(a *APNs) map[string]any {
		payload, _ := a.render(n)
		return payload["aps"].(map[string]any)
	}
	if got := aps(&APNs{})["interruption-level"]; got != "time-sensitive" {
		t.Fatalf("interruption-level = %v", got)
	}
	critical := aps(&APNs{critical: true})
	if critical["interruption-level"] != "critical" {
		t.Fatalf("critical = %v", critical)
	}
	// Un message ordinaire reste ordinaire.
	n.Urgent = false
	if _, set := aps(&APNs{critical: true})["interruption-level"]; set {
		t.Fatal("plain message got an interruption level")
	}
}
