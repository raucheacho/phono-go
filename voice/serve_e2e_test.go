package voice_test

import (
	"context"
	"sync"
	"testing"
	"time"

	phono "github.com/raucheacho/phono-go"
	"github.com/raucheacho/phono-go/voice"
)

// Serve et Dial de bout en bout : jean appelle le bot, qui décroche tout seul,
// lui parle à 16 kHz, l'entend, et voit l'appel finir quand jean raccroche.
//
//	PHONO_E2E_URL=http://localhost:8089 go test ./voice -run E2EServe -v
func TestE2EServeAndDial(t *testing.T) {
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

	// Contacts : le bot voit jean dans son équipe.
	contacts, err := bot.Contacts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, c := range contacts.Team {
		found = found || c.ID == jeanMe.Handle.ID
	}
	if !found {
		t.Fatalf("jean not in the bot's team: %+v", contacts)
	}

	const rate = 16000
	var (
		mu       sync.Mutex
		botHeard time.Duration
		peer     phono.Handle
	)
	handled := make(chan struct{})
	serveCtx, stopServe := context.WithCancel(ctx)
	served := make(chan error, 1)
	go func() {
		served <- voice.Serve(serveCtx, bot, voice.Options{Rate: rate}, func(ctx context.Context, call *voice.Call) {
			defer close(handled)
			mu.Lock()
			peer = call.Peer
			mu.Unlock()
			call.OnSpeech(func(pcm []int16) {
				if len(pcm) != voice.FrameSamples*rate/voice.SampleRate {
					t.Errorf("frame of %d samples at %d Hz", len(pcm), rate)
				}
				if voice.Level(pcm) > -30 {
					mu.Lock()
					botHeard += time.Duration(len(pcm)) * time.Second / rate
					mu.Unlock()
				}
			})
			call.Write(toneAt(440, time.Second, rate))
			<-ctx.Done() // jusqu'à ce que jean raccroche
		})
	}()
	time.Sleep(time.Second) // le temps que Serve écoute

	call, err := voice.Dial(ctx, jean, botMe.Handle.Handle, voice.Options{Rate: rate})
	if err != nil {
		t.Fatal(err)
	}
	var jeanHeard time.Duration
	var jmu sync.Mutex
	call.OnSpeech(func(pcm []int16) {
		if voice.Level(pcm) > -30 {
			jmu.Lock()
			jeanHeard += time.Duration(len(pcm)) * time.Second / rate
			jmu.Unlock()
		}
	})
	if call.Peer.ID != botMe.Handle.ID {
		t.Fatalf("peer = %+v", call.Peer)
	}
	time.Sleep(300 * time.Millisecond)
	call.Write(toneAt(660, time.Second, rate))
	call.Drain(ctx)
	time.Sleep(1500 * time.Millisecond)

	if err := call.Hangup(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-handled:
	case <-time.After(10 * time.Second):
		t.Fatal("the bot's handler did not see the hangup")
	}

	mu.Lock()
	defer mu.Unlock()
	jmu.Lock()
	defer jmu.Unlock()
	if peer.ID != jeanMe.Handle.ID {
		t.Fatalf("the bot saw peer %+v", peer)
	}
	if jeanHeard < 800*time.Millisecond {
		t.Fatalf("jean heard %v of the bot", jeanHeard)
	}
	if botHeard < 800*time.Millisecond {
		t.Fatalf("the bot heard %v of jean", botHeard)
	}

	stopServe()
	if err := <-served; err != context.Canceled {
		t.Fatalf("Serve returned %v", err)
	}
}

// Accept refuse : l'appel finit sans être décroché, et Dial le dit.
func TestE2EServeReject(t *testing.T) {
	_, jean, bot := setupE2E(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	botMe, err := bot.Me(ctx)
	if err != nil {
		t.Fatal(err)
	}
	go voice.Serve(ctx, bot, voice.Options{
		Accept: func(context.Context, *phono.Call) bool { return false },
	}, func(context.Context, *voice.Call) { t.Error("handler called for a refused call") })
	time.Sleep(time.Second)

	if _, err := voice.Dial(ctx, jean, botMe.Handle.Handle, voice.Options{}); err == nil {
		t.Fatal("Dial succeeded on a refused call")
	}
}

func toneAt(freq float64, d time.Duration, rate int) []int16 {
	return voice.Resample(tone(freq, d), voice.SampleRate, rate)
}
