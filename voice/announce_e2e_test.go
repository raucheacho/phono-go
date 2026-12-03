package voice_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"testing"
	"time"

	phono "github.com/raucheacho/phono-go"
)

// Un appel qui n'aboutit pas rend l'annonce d'opérateur, un fichier que
// l'agent peut lire.
func TestE2EAnnouncements(t *testing.T) {
	_, _, bot := setupE2E(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	_, err := bot.Call(ctx, "personne.nulle-part")
	var e *phono.Error
	if !errors.As(err, &e) || e.Code != "handle_not_found" || e.Announcement == nil || e.Announcement.Code != "not_assigned" {
		t.Fatalf("call unknown: %v (%+v)", err, e)
	}

	list, err := bot.Announcements(ctx, "en")
	if err != nil || len(list) != 3 || list["busy"].Lang != "en" {
		t.Fatalf("announcements: %v %+v", err, list)
	}
	for _, url := range []string{e.Announcement.URL, list["busy"].URL} {
		resp, err := http.Get(url)
		if err != nil {
			t.Fatal(err)
		}
		head := make([]byte, 4)
		_, _ = io.ReadFull(resp.Body, head)
		resp.Body.Close()
		if resp.StatusCode != 200 || string(head) != "OggS" {
			t.Fatalf("%s: %d %q", url, resp.StatusCode, head)
		}
	}

	declined := "declined"
	if phono.AnnouncementFor(&phono.Call{EndReason: &declined}) != "unavailable" {
		t.Fatal("AnnouncementFor declined")
	}
}
