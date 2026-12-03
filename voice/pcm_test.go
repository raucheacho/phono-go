package voice

import (
	"bytes"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func sine(freq float64, seconds float64) []int16 {
	n := int(seconds * SampleRate)
	out := make([]int16, n)
	for i := range out {
		out[i] = int16(8000 * math.Sin(2*math.Pi*freq*float64(i)/SampleRate))
	}
	return out
}

// Un vocal fait ici doit se relire ici, garder sa durée et son énergie.
func TestOggRoundTrip(t *testing.T) {
	in := sine(440, 1.5)
	data, err := EncodeOgg(in)
	if err != nil {
		t.Fatal(err)
	}
	out, err := DecodeOgg(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	// 1,5 s arrondi à la trame supérieure.
	if len(out) != 75*FrameSamples {
		t.Fatalf("decoded %d samples, want %d", len(out), 75*FrameSamples)
	}
	if lvl := Level(out[FrameSamples*10 : FrameSamples*60]); lvl < -20 {
		t.Fatalf("decoded level %.1f dBFS: the tone was lost", lvl)
	}
}

// …et un lecteur tiers doit l'accepter : c'est ce qui garantit que le CRC,
// les pages et l'en-tête OpusHead sont conformes, pas seulement cohérents
// avec notre propre lecteur.
func TestOggIsReadableByFFprobe(t *testing.T) {
	ffprobe, err := exec.LookPath("ffprobe")
	if err != nil {
		t.Skip("ffprobe not installed")
	}
	data, err := EncodeOgg(sine(300, 2))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "note.ogg")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(ffprobe, "-v", "error", "-show_entries",
		"stream=codec_name,sample_rate,channels:format=duration", "-of", "default=nw=1", path).CombinedOutput()
	if err != nil {
		t.Fatalf("ffprobe: %v: %s", err, out)
	}
	s := string(out)
	for _, want := range []string{"codec_name=opus", "sample_rate=48000", "channels=1"} {
		if !strings.Contains(s, want) {
			t.Fatalf("ffprobe output lacks %q:\n%s", want, s)
		}
	}
	for _, line := range strings.Split(s, "\n") {
		if d, ok := strings.CutPrefix(line, "duration="); ok {
			secs, _ := strconv.ParseFloat(d, 64)
			if math.Abs(secs-2) > 0.05 {
				t.Fatalf("duration %.3f s, want 2 s", secs)
			}
		}
	}
}

func TestResample(t *testing.T) {
	in := make([]int16, 24000) // 1 s à 24 kHz
	if got := len(Resample(in, 24000, 48000)); got != 48000 {
		t.Fatalf("24k→48k: %d samples", got)
	}
	if got := len(Resample(make([]int16, 48000), 48000, 16000)); got != 16000 {
		t.Fatalf("48k→16k: %d samples", got)
	}
}

func TestLevel(t *testing.T) {
	if l := Level(make([]int16, 960)); l != -90 {
		t.Fatalf("silence = %.1f", l)
	}
	// Amplitude 8000 : RMS = 8000/√2/32768, soit -15,3 dBFS.
	if l := Level(sine(440, 0.02)); l < -16 || l > -14.5 {
		t.Fatalf("tone = %.1f dBFS", l)
	}
}
