package voice_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"sync"
	"testing"
	"time"

	phono "github.com/raucheacho/phono-go"
	"github.com/raucheacho/phono-go/ogg"
	"github.com/raucheacho/phono-go/voice"
	"github.com/raucheacho/phono-go/wire"
)

// Le talkie de bout en bout, contre une vraie stack (API, Konet) :
//
//	PHONO_E2E_URL=http://localhost:8080 go test ./voice -run TalkieE2E -v
//
// Un agent prend la parole avec un fichier ; Jean l'entend en direct sur le
// canal. Puis Jean parle en direct, et l'agent ne peut pas lui couper la
// parole. Les deux prises sont rangées par le serveur.
func TestTalkieE2E(t *testing.T) {
	_, jean, bot := setupE2E(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	botMe, err := bot.Me(ctx)
	if err != nil {
		t.Fatal(err)
	}
	jeanMe, err := jean.Me(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ch, err := jean.CreateChannel(ctx, "Secteur nord", []string{botMe.Handle.Handle})
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(500 * time.Millisecond) // l'écouteur du serveur rejoint le canal

	// Jean écoute le canal en direct.
	live, err := jean.JoinChannel(ctx, ch.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer live.Close()
	var mu sync.Mutex
	frames := map[string]int{}
	holders := []string{}
	live.OnFrame(func(speaker string, f wire.Frame) {
		mu.Lock()
		frames[speaker]++
		mu.Unlock()
	})
	live.OnFloor(func(holder string) {
		mu.Lock()
		holders = append(holders, holder)
		mu.Unlock()
	})

	// Jean apparaît à l'écoute du canal (l'auditeur du serveur, non).
	present := false
	for i := 0; i < 30 && !present; i++ {
		for _, id := range live.Online() {
			present = present || id == jeanMe.Handle.ID
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !present {
		t.Fatalf("presence = %v", live.Online())
	}
	for _, id := range live.Online() {
		if id == "talkie-listener" {
			t.Fatal("the server listener shows as a member")
		}
	}

	// L'agent parle avec un fichier : deux secondes.
	oggData, err := voice.EncodeOgg(tone(440, 2*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	d, err := bot.Speak(ctx, ch.ID, bytes.NewReader(oggData), "reponse.ogg")
	if err != nil {
		t.Fatal(err)
	}
	if d < 1900*time.Millisecond || d > 2100*time.Millisecond {
		t.Fatalf("duration = %s", d)
	}
	// Pendant qu'il parle, personne d'autre ne prend le canal.
	if err := live.Press(ctx); !errors.Is(err, phono.ErrFloorBusy) {
		t.Fatalf("press while the agent speaks: %v", err)
	}
	time.Sleep(d + 1500*time.Millisecond)

	mu.Lock()
	got := frames[botMe.Handle.ID]
	mu.Unlock()
	if got < 90 {
		t.Fatalf("jean heard %d frames from the agent (%v)", got, frames)
	}

	// Jean parle en direct : une seconde, au rythme de la voix.
	packets := opusPackets(t, tone(660, time.Second))
	if err := live.Press(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := bot.Speak(ctx, ch.ID, bytes.NewReader(oggData), "x.ogg"); !errors.Is(err, phono.ErrFloorBusy) {
		t.Fatalf("agent speaking over jean: %v", err)
	}
	tick := time.NewTicker(20 * time.Millisecond)
	for _, p := range packets {
		if err := live.SendOpus(p); err != nil {
			t.Fatal(err)
		}
		<-tick.C
	}
	tick.Stop()
	if err := live.Release(ctx); err != nil {
		t.Fatal(err)
	}

	mu.Lock()
	seenBot, seenJean := false, false
	for _, h := range holders {
		seenBot = seenBot || h == botMe.Handle.ID
		seenJean = seenJean || h == jeanMe.Handle.ID
	}
	mu.Unlock()
	if !seenBot || !seenJean {
		t.Fatalf("floor holders = %v", holders)
	}

	// Les deux prises sont rangées, attribuées, avec leur audio.
	deadline := time.Now().Add(10 * time.Second)
	var ts []phono.Transmission
	for {
		ts, err = jean.Transmissions(ctx, ch.ID, nil, 10)
		if err != nil {
			t.Fatal(err)
		}
		if len(ts) >= 2 || time.Now().After(deadline) {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	if len(ts) != 2 {
		t.Fatalf("transmissions = %d", len(ts))
	}
	// La plus récente d'abord : Jean, puis l'agent.
	if ts[0].Speaker == nil || ts[0].Speaker.ID != jeanMe.Handle.ID || ts[1].Speaker == nil || ts[1].Speaker.ID != botMe.Handle.ID {
		t.Fatalf("speakers = %+v / %+v", ts[0].Speaker, ts[1].Speaker)
	}
	if ts[1].DurationMs < 1900 || ts[0].DurationMs < 900 || ts[0].MediaID == nil {
		t.Fatalf("durations = %d, %d", ts[1].DurationMs, ts[0].DurationMs)
	}
	audio, err := bot.Media(ctx, *ts[0].MediaID)
	if err != nil || len(audio) == 0 {
		t.Fatalf("media: %v", err)
	}
	t.Logf("agent %d ms, jean %d ms, %d frames heard", ts[1].DurationMs, ts[0].DurationMs, got)
}

// opusPackets encode du PCM en paquets Opus de 20 ms.
func opusPackets(t *testing.T, pcm []int16) [][]byte {
	t.Helper()
	data, err := voice.EncodeOgg(pcm)
	if err != nil {
		t.Fatal(err)
	}
	r, err := ogg.NewReader(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	var out [][]byte
	for {
		p, err := r.ReadPacket()
		if errors.Is(err, io.EOF) {
			return out
		}
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, p)
	}
}
