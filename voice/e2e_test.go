package voice_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"os"
	"sync"
	"testing"
	"time"

	phono "github.com/raucheacho/phono-go"
	"github.com/raucheacho/phono-go/voice"
)

// Le test de bout en bout : un vrai backend, un vrai Konet, de l'audio qui
// passe vraiment.
//
//	PHONO_E2E_URL=http://localhost:8089 go test ./voice -run E2E -v
//
// Il prépare tout par l'API du dashboard : un compte, une organisation qui
// enregistre ses appels, @jean (un « téléphone ») et @bot (un agent).

type bootstrap struct {
	url     string
	session string
	orgID   string
}

func (b *bootstrap) call(t *testing.T, method, path string, body, out any) {
	t.Helper()
	raw, _ := json.Marshal(body)
	req, _ := http.NewRequest(method, b.url+path, bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	if b.session != "" {
		req.Header.Set("Authorization", "Bearer "+b.session)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		var e map[string]any
		json.NewDecoder(resp.Body).Decode(&e)
		t.Fatalf("%s %s: %d %v", method, path, resp.StatusCode, e)
	}
	if out != nil {
		json.NewDecoder(resp.Body).Decode(out)
	}
}

// setupE2E renvoie un client pour le téléphone de jean et un pour le bot.
func setupE2E(t *testing.T) (b *bootstrap, jean, bot *phono.Client) {
	base := os.Getenv("PHONO_E2E_URL")
	if base == "" {
		t.Skip("PHONO_E2E_URL not set")
	}
	b = &bootstrap{url: base}
	suffix := fmt.Sprint(time.Now().UnixNano() % 1_000_000_000)

	var auth struct {
		Token string `json:"token"`
	}
	b.call(t, "POST", "/auth/register", map[string]string{
		"display_name": "E2E", "email": "e2e" + suffix + "@phono.test", "password": "motdepasse",
	}, &auth)
	b.session = auth.Token

	var org struct {
		Org struct {
			ID string `json:"id"`
		} `json:"org"`
	}
	b.call(t, "POST", "/orgs", map[string]string{"slug": "e2e" + suffix, "name": "E2E"}, &org)
	b.orgID = org.Org.ID
	b.call(t, "PATCH", "/orgs/"+b.orgID+"/", map[string]bool{"record_calls": true}, nil)

	var jeanH, botH struct {
		ID string `json:"id"`
	}
	b.call(t, "POST", "/orgs/"+b.orgID+"/handles", map[string]string{"name": "jean", "display_name": "Jean"}, &jeanH)
	b.call(t, "POST", "/orgs/"+b.orgID+"/handles", map[string]string{"name": "bot", "display_name": "Bot", "kind": "agent"}, &botH)

	var pairing struct {
		Code string `json:"code"`
	}
	b.call(t, "POST", "/orgs/"+b.orgID+"/handles/"+jeanH.ID+"/pairing", nil, &pairing)
	var device struct {
		Token string `json:"token"`
	}
	saved := b.session
	b.session = ""
	b.call(t, "POST", "/pair", map[string]string{"code": pairing.Code, "platform": "android"}, &device)
	b.session = saved

	var key struct {
		Secret string `json:"secret"`
	}
	b.call(t, "POST", "/orgs/"+b.orgID+"/keys", map[string]string{"handle_id": botH.ID, "name": "e2e"}, &key)

	return b, phono.New(base, device.Token), phono.New(base, key.Secret)
}

func tone(freq float64, d time.Duration) []int16 {
	n := int(d.Seconds() * voice.SampleRate)
	out := make([]int16, n)
	for i := range out {
		out[i] = int16(9000 * math.Sin(2*math.Pi*freq*float64(i)/voice.SampleRate))
	}
	return out
}

// heard compte, par émetteur, la durée de PCM reçue au-dessus d'un seuil.
type heard struct {
	mu   sync.Mutex
	loud map[string]time.Duration
}

func (h *heard) feed(sender string, pcm []int16) {
	if voice.Level(pcm) > -30 {
		h.mu.Lock()
		h.loud[sender] += time.Duration(len(pcm)) * time.Second / voice.SampleRate
		h.mu.Unlock()
	}
}

func (h *heard) of(sender string) time.Duration {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.loud[sender]
}

func TestE2EMessageAndCall(t *testing.T) {
	_, jean, bot := setupE2E(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	jeanMe, err := jean.Me(ctx)
	if err != nil {
		t.Fatal(err)
	}
	botMe, err := bot.Me(ctx)
	if err != nil {
		t.Fatal(err)
	}

	// Jean écoute ses événements, comme l'app ouverte.
	events := make(chan phono.Event, 32)
	go jean.Listen(ctx, func(ev phono.Event) { events <- ev })
	waitEvent := func(typ string) phono.Event {
		t.Helper()
		for {
			select {
			case ev := <-events:
				if ev.Type == typ {
					return ev
				}
			case <-time.After(10 * time.Second):
				t.Fatalf("no %s event", typ)
			}
		}
	}
	time.Sleep(500 * time.Millisecond) // le temps de rejoindre l'inbox

	// 1. Un message de l'agent arrive en temps réel.
	if _, err := bot.SendText(ctx, jeanMe.Handle.Handle, "Bonjour Jean"); err != nil {
		t.Fatal(err)
	}
	m, err := waitEvent(phono.EventMessageCreated).Message()
	if err != nil || m.Message.Text() != "Bonjour Jean" || m.Sender.Handle != botMe.Handle.Handle {
		t.Fatalf("message event = %+v, %v", m, err)
	}

	// 2. L'agent appelle ; ça sonne chez jean, qui décroche.
	call, err := bot.Call(ctx, jeanMe.Handle.Handle)
	if err != nil {
		t.Fatal(err)
	}
	ringing, _ := waitEvent(phono.EventCallRinging).Call()
	if ringing.ID != call.ID || !ringing.Recorded {
		t.Fatalf("ringing = %+v", ringing)
	}
	answered, err := jean.Answer(ctx, call.ID)
	if err != nil || answered.Status != phono.CallActive {
		t.Fatalf("answer: %+v, %v", answered, err)
	}

	// 3. Les deux rejoignent l'audio et parlent à tour de rôle, en PCM.
	botAudio, err := bot.JoinAudio(ctx, call)
	if err != nil {
		t.Fatal(err)
	}
	defer botAudio.Close()
	jeanAudio, err := jean.JoinAudio(ctx, answered)
	if err != nil {
		t.Fatal(err)
	}
	defer jeanAudio.Close()

	botVoice, _ := voice.Open(botAudio)
	defer botVoice.Close()
	jeanVoice, _ := voice.Open(jeanAudio)
	defer jeanVoice.Close()

	atJean := &heard{loud: map[string]time.Duration{}}
	atBot := &heard{loud: map[string]time.Duration{}}
	jeanVoice.OnSpeech(atJean.feed)
	botVoice.OnSpeech(atBot.feed)
	time.Sleep(time.Second) // l'enregistreur rejoint l'appel au décroché

	// L'agent « dit » une seconde, comme un TTS en flux.
	botVoice.Write(tone(440, time.Second))
	if err := botVoice.Drain(ctx); err != nil {
		t.Fatal(err)
	}
	// Jean répond, l'agent l'interrompt à mi-chemin : il se tait.
	jeanVoice.Write(tone(660, time.Second))
	botVoice.Write(tone(220, 3*time.Second))
	time.Sleep(300 * time.Millisecond)
	botVoice.Interrupt()
	if botVoice.Speaking() {
		t.Fatal("still speaking after Interrupt")
	}
	jeanVoice.Drain(ctx)
	time.Sleep(500 * time.Millisecond)

	if got := atJean.of(botMe.Handle.ID); got < 900*time.Millisecond {
		t.Fatalf("jean heard %v of the bot, want ~1.3 s", got)
	}
	if got := atJean.of(botMe.Handle.ID); got > 2*time.Second {
		t.Fatalf("jean heard %v of the bot: Interrupt did not cut the 3 s", got)
	}
	if got := atBot.of(jeanMe.Handle.ID); got < 900*time.Millisecond {
		t.Fatalf("the bot heard %v of jean, want ~1 s", got)
	}
	// Personne ne s'entend lui-même.
	if got := atBot.of(botMe.Handle.ID); got != 0 {
		t.Fatalf("the bot heard itself for %v", got)
	}

	// 4. On raccroche ; les pistes enregistrées apparaissent.
	ended, err := bot.Hangup(ctx, call.ID)
	if err != nil || ended.Status != phono.CallEnded {
		t.Fatalf("hangup: %+v, %v", ended, err)
	}
	waitEvent(phono.EventCallEnded)

	final, err := bot.WaitCall(ctx, call.ID, func(c *phono.Call) bool {
		for _, p := range c.Participants {
			if p.RecordingMediaID == nil {
				return false
			}
		}
		return true
	})
	if err != nil {
		t.Fatalf("recordings never appeared: %v", err)
	}
	for _, p := range final.Participants {
		data, err := bot.Media(ctx, *p.RecordingMediaID)
		if err != nil {
			t.Fatal(err)
		}
		pcm, err := voice.DecodeOgg(bytes.NewReader(data))
		if err != nil {
			t.Fatalf("track of %s: %v", p.Handle.Handle, err)
		}
		loud := 0
		for off := 0; off+voice.FrameSamples <= len(pcm); off += voice.FrameSamples {
			if voice.Level(pcm[off:off+voice.FrameSamples]) > -30 {
				loud++
			}
		}
		t.Logf("track %s: %.2f s, %.2f s of speech", p.Handle.Handle,
			float64(len(pcm))/voice.SampleRate, float64(loud)*0.02)
		if loud < 40 {
			t.Fatalf("track of %s holds only %d frames of speech", p.Handle.Handle, loud)
		}
	}
}
