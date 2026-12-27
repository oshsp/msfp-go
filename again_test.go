package msfp_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/oshsp/msfp-go"
	"github.com/oshsp/msfp-go/wire"
)

// loseAnswers makes s lose the next n answers to a call: a proxy in front
// of it answers in its place, unsigned.
func (s *server) loseAnswers(call string, n int) {
	var mu sync.Mutex
	s.setRewrite(func(path string, h http.Header, body []byte) ([]byte, bool) {
		mu.Lock()
		defer mu.Unlock()
		if !strings.HasSuffix(path, "/"+call) || n == 0 {
			return nil, false
		}
		n--
		h.Del(wire.HeaderSignature)
		h.Set("X-Test-Status", "502")
		return []byte("bad gateway"), true
	})
}

func requestIDOf(t *testing.T, x exchange) string {
	t.Helper()
	var in struct {
		RequestID string `json:"requestId"`
	}
	if err := json.Unmarshal([]byte(x.reqBody), &in); err != nil {
		t.Fatal(err)
	}
	return in.RequestID
}

// A play whose answer is lost is sent once more with its requestId, and
// starts one playback (OMLP playing 2.3): the limits count one, and what
// it replaces ends once.
func TestPlayAnswerLost(t *testing.T) {
	ctx := context.Background()
	h := filmHost()
	s := newSharing(t, h, msfp.Config{}, msfp.Config{})
	old, err := s.b.eng.Play(ctx, s.onB.ID, msfp.PlayRequest{Title: "movie/tmdb/949"})
	if err != nil {
		t.Fatal(err)
	}
	s.a.loseAnswers("play", 1)
	pb, err := s.b.eng.Play(ctx, s.onB.ID, msfp.PlayRequest{Title: "movie/tmdb/949", Replaces: old.ID})
	if err != nil {
		t.Fatal(err)
	}
	waitAll(s.a, s.b)
	plays := s.a.exchanges("play")
	if len(plays) != 3 || plays[1].reqBody != plays[2].reqBody || plays[1].reqSig == plays[2].reqSig {
		t.Fatalf("%d plays asked, want the lost one again, signed anew", len(plays))
	}
	first, second := requestIDOf(t, plays[0]), requestIDOf(t, plays[1])
	if len(first) != 22 || len(second) != 22 || first == second {
		t.Errorf("requestIds %q and %q: want 128 random bits, new for each playback", first, second)
	}
	if live := s.a.eng.Playbacks(); len(live) != 1 {
		t.Errorf("live at the owner: %+v, want one", live)
	}
	h.mu.Lock()
	if len(h.started) != 2 || len(h.stopped) != 1 || h.stopped["h1"] != msfp.EndReplaced {
		t.Errorf("%d started, stopped %v", len(h.started), h.stopped)
	}
	h.mu.Unlock()
	if err := s.b.eng.Stop(ctx, pb.ID, -1); err != nil {
		t.Fatal(err)
	}
	waitAll(s.a, s.b)
	if live := s.a.eng.Playbacks(); len(live) != 0 {
		t.Errorf("still live after its stop: %+v", live)
	}

	// Lost twice: busy now, and no third request.
	s.a.loseAnswers("play", 2)
	if _, err := s.b.eng.Play(ctx, s.onB.ID, msfp.PlayRequest{Title: "movie/tmdb/949"}); !errors.Is(err, msfp.ErrServerBusy) {
		t.Errorf("both answers lost: %v", err)
	}
	if n := len(s.a.exchanges("play")); n != 5 {
		t.Errorf("%d plays asked in all, want 5", n)
	}

	// Its playback over before it is asked again: busy now, a new Play
	// starts another.
	var once sync.Once
	s.a.setRewrite(func(path string, h http.Header, body []byte) ([]byte, bool) {
		lost := false
		if strings.HasSuffix(path, "/play") {
			once.Do(func() {
				lost = true
				for _, v := range s.a.eng.Playbacks() {
					s.a.eng.StopPlayback(v.ID, msfp.EndOperator)
				}
				h.Del(wire.HeaderSignature)
				h.Set("X-Test-Status", "502")
			})
		}
		return []byte("bad gateway"), lost
	})
	if _, err := s.b.eng.Play(ctx, s.onB.ID, msfp.PlayRequest{Title: "movie/tmdb/949"}); !errors.Is(err, msfp.ErrServerBusy) {
		t.Errorf("a playback over meanwhile: %v", err)
	}
	if x := s.a.lastExchange(); x.status != 410 || !strings.Contains(x.resBody, `"playback-stopped"`) {
		t.Errorf("answered %d %s, want 410 playback-stopped", x.status, x.resBody)
	}
	if _, err := s.b.eng.Play(ctx, s.onB.ID, msfp.PlayRequest{Title: "movie/tmdb/949"}); err != nil {
		t.Errorf("a new play: %v", err)
	}

	// No connection at all: asked once.
	s.a.setRewrite(nil)
	s.a.srv.Close()
	begun := time.Now()
	if _, err := s.b.eng.Play(ctx, s.onB.ID, msfp.PlayRequest{Title: "movie/tmdb/949"}); !errors.Is(err, msfp.ErrServerBusy) || time.Since(begun) > 5*time.Second {
		t.Errorf("no connection: %v after %v", err, time.Since(begun))
	}
}

// The owning side's memory of a requestId (OMLP playing 2.3): the same
// answer while its playback lives, without keeping it alive; 410 for an
// hour after; 400 for another request; a refused play isn't remembered,
// nor one of another pairing.
func TestRequestIDRemembered(t *testing.T) {
	ctx := context.Background()
	clock := newClock(time.Now().Unix())
	h := filmHost()
	s := newSharing(t, h, msfp.Config{Clock: clock}, msfp.Config{Clock: clock})
	if err := s.a.eng.SetLimits(ctx, s.onA.ID, msfp.Limits{Streams: 1, Transcodes: 1}); err != nil {
		t.Fatal(err)
	}
	play := func(body string) exchange {
		t.Helper()
		var raw json.RawMessage
		s.b.eng.CallForTest(ctx, s.onB.ID, "play", json.RawMessage(body), &raw)
		x := s.a.exchanges("play")
		return x[len(x)-1]
	}
	want := func(what string, x exchange, status int, problem string) {
		t.Helper()
		if x.status != status || problem != "" && !strings.Contains(x.resBody, `"type":"`+problem+`"`) {
			t.Errorf("%s: %d %s, want %d %s", what, x.status, x.resBody, status, problem)
		}
	}
	const body = `{"title":"movie/tmdb/949","requestId":"R1"}`
	first := play(body)
	want("the first", first, 200, "")
	again := play(`{"later":true, "requestId":"R1", "title":"movie/tmdb/949"}`)
	if again.resBody != first.resBody || again.resSig == first.resSig {
		t.Errorf("sent again: %s, want the same answer, signed anew: %s", again.resBody, first.resBody)
	}
	want("another request with it", play(`{"title":"movie/tmdb/949","purpose":"play","requestId":"R1"}`), 400, "invalid-request")
	want("another requestId, the one stream in use", play(`{"title":"movie/tmdb/949","requestId":"R2"}`), 409, "stream-limit-reached")
	want("a malformed requestId", play(`{"title":"movie/tmdb/949","requestId":"a.b"}`), 400, "invalid-request")

	// Sent again is no use: the playback idles out all the same (120
	// seconds by default), noticed at the next request.
	clock.Add(100 * time.Second)
	if x := play(body); x.resBody != first.resBody {
		t.Errorf("sent again after 100 seconds: %d %s", x.status, x.resBody)
	}
	clock.Add(30 * time.Second)
	want("sent again once idle", play(body), 410, "playback-stopped")
	want("another request, ended", play(`{"title":"movie/tmdb/949","startPositionMs":1,"requestId":"R1"}`), 400, "invalid-request")
	want("R2, refused before", play(`{"title":"movie/tmdb/949","requestId":"R2"}`), 200, "")
	clock.Add(59 * time.Minute)
	s.a.eng.RunOnce(ctx)
	want("59 minutes after it ended", play(body), 410, "playback-stopped")
	clock.Add(2 * time.Minute)
	x := play(body)
	want("over an hour after it ended", x, 200, "")
	if x.resBody == first.resBody {
		t.Error("the same playback, an hour after it ended")
	}
}

// Two plays with one requestId that come together start one playback; the
// second is answered as the first, or judged anew when the first is
// refused.
func TestRequestIDTogether(t *testing.T) {
	ctx := context.Background()
	for _, refused := range []bool{false, true} {
		h := filmHost()
		s := newSharing(t, h, msfp.Config{}, msfp.Config{})
		h.mu.Lock()
		h.hold, h.entered = make(chan struct{}), make(chan struct{}, 4)
		if refused {
			h.startErr = msfp.ErrNotPlayable
		}
		h.mu.Unlock()
		answers := make(chan string, 2)
		ask := func() {
			var raw json.RawMessage
			s.b.eng.CallForTest(ctx, s.onB.ID, "play", json.RawMessage(`{"title":"movie/tmdb/949","requestId":"R1"}`), &raw)
			answers <- string(raw)
		}
		go ask()
		<-h.entered
		go ask()
		select {
		case <-h.entered:
			t.Error("the second started while the first was being answered")
		case <-time.After(300 * time.Millisecond):
		}
		close(h.hold)
		a, b := <-answers, <-answers
		h.mu.Lock()
		started := len(h.started)
		h.mu.Unlock()
		switch {
		case !refused && (a == "" || a != b || started != 1):
			t.Errorf("%d started, answers %s and %s", started, a, b)
		case refused && (a != "" || b != "" || len(h.entered) != 1):
			t.Errorf("refused: answers %q and %q, %d judged after the first", a, b, len(h.entered))
		}
	}
}

// Only an absent next ends a reading (OMLP listing 3.1): an empty one, or
// one that doesn't go on, fails it, whole or of changes, and the list and
// the seq kept stay as they were.
func TestNextThatDoesNotGoOn(t *testing.T) {
	ctx := context.Background()
	h := newFakeHost()
	h.film("films", "movie/tmdb/1", "en")
	h.film("films", "movie/tmdb/2", "en")
	s := newSharing(t, h, msfp.Config{}, msfp.Config{})
	read := func() (msfp.PeerRecord, []string) {
		var rec *msfp.PeerRecord
		if err := s.b.store.Read(ctx, func(tx msfp.Tx) error {
			var err error
			rec, err = tx.Peer(s.onB.ID)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return *rec, keysOf(s.peerTitles(t))
	}
	before, keys := read()
	if len(keys) != 2 || before.CatalogRead.Seq == 0 {
		t.Fatalf("kept %v, seq %d", keys, before.CatalogRead.Seq)
	}
	h.remove("movie/tmdb/1")
	h.film("films", "movie/tmdb/3", "en")
	s.a.eng.CatalogChanged()
	for _, whole := range []bool{false, true} {
		if whole {
			if err := s.b.store.Update(ctx, func(tx msfp.Tx) error {
				rec, err := tx.Peer(s.onB.ID)
				if err != nil {
					return err
				}
				rec.CatalogRead.Seq = 0
				before.CatalogRead.Seq = 0
				return tx.PutPeer(*rec)
			}); err != nil {
				t.Fatal(err)
			}
		}
		for _, next := range []string{`""`, `"a"`} {
			pages, changes := 0, false
			s.a.setRewrite(func(path string, _ http.Header, body []byte) ([]byte, bool) {
				if !strings.HasSuffix(path, "/titles") {
					return nil, false
				}
				var m map[string]json.RawMessage
				if json.Unmarshal(body, &m) != nil {
					return nil, false
				}
				pages++
				changes = string(m["changes"]) == "true"
				m["next"] = json.RawMessage(next)
				b, _ := json.Marshal(m)
				return b, true
			})
			_, err := s.b.eng.ReadNow(ctx, s.onB.ID)
			after, now := read()
			// "a" goes on from "", and not from itself.
			want := map[string]int{`""`: 1, `"a"`: 2}[next]
			if !errors.Is(err, msfp.ErrUnreachable) || pages != want || changes == whole {
				t.Errorf("next %s, whole %v: %v after %d pages (changes %v)", next, whole, err, pages, changes)
			}
			if !slices.Equal(now, keys) || after.CatalogRead.Seq != before.CatalogRead.Seq {
				t.Errorf("next %s, whole %v: now %v, seq %d; a failed reading changes nothing", next, whole, now, after.CatalogRead.Seq)
			}
		}
	}
	s.a.setRewrite(nil)
	if _, err := s.b.eng.ReadNow(ctx, s.onB.ID); err != nil {
		t.Fatal(err)
	}
	if _, now := read(); !slices.Equal(now, []string{"movie/tmdb/2", "movie/tmdb/3"}) {
		t.Errorf("read in full: %v", now)
	}
}

// A reading of more changes than are worth holding until its last page
// becomes one of the whole list.
func TestManyChangesReadWhole(t *testing.T) {
	ctx := context.Background()
	h := newFakeHost()
	h.film("films", "movie/tmdb/1", "en")
	s := newSharing(t, h, msfp.Config{}, msfp.Config{})
	h.film("films", "movie/tmdb/2", "en")
	s.a.eng.CatalogChanged()
	pages := 0
	s.a.setRewrite(func(path string, _ http.Header, _ []byte) ([]byte, bool) {
		if !strings.HasSuffix(path, "/titles") || pages > 10 {
			return nil, false
		}
		pages++
		gone := make([]string, 5000)
		for i := range gone {
			gone[i] = fmt.Sprintf("movie/tmdb/%d%04d", pages+100, i)
		}
		b, _ := json.Marshal(map[string]any{"titles": []any{}, "changes": true, "gone": gone, "seq": 9, "next": gone[4999]})
		return b, true
	})
	if _, err := s.b.eng.ReadNow(ctx, s.onB.ID); err != nil {
		t.Fatal(err)
	}
	x := s.a.exchanges("titles")
	if last := x[len(x)-1]; pages != 11 || !strings.Contains(last.reqBody, `"after":"","since":0`) {
		t.Errorf("%d pages of changes, then %s", pages, last.reqBody)
	}
	if keys := keysOf(s.peerTitles(t)); !slices.Equal(keys, []string{"movie/tmdb/1", "movie/tmdb/2"}) {
		t.Errorf("kept %v", keys)
	}
}

// An extra is sent in a library that holds its title too, the first of
// them, whichever library its title is sent in (OMLP listing 3.5); and
// follows its title when the title's libraries change.
func TestExtraInAnotherLibrary(t *testing.T) {
	ctx := context.Background()
	h := newFakeHost()
	h.libs = []msfp.Library{{ID: "one", Name: "One"}, {ID: "two", Name: "Two"}, {ID: "three", Name: "Three"}}
	h.film("one", "movie/tmdb/1", "en")
	in := func(key string, libs ...string) {
		h.mu.Lock()
		h.titles[key].Common().Libraries = libs
		h.mu.Unlock()
	}
	in("movie/tmdb/1", "one", "two")
	for key, lib := range map[string]string{"a": "one", "b": "two", "c": "three"} {
		k := "movie/tmdb/1/x/" + key
		h.titles[k] = &msfp.VideoTitle{TitleCommon: msfp.TitleCommon{Key: k, Kind: "extra", Libraries: []string{lib}},
			ExtraType: "trailer", Copies: oneCopy(k)}
	}
	s := newSharing(t, h, msfp.Config{}, msfp.Config{})
	pub := map[string]string{}
	libs, err := s.b.eng.TheirLibraries(ctx, s.onB.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range libs {
		pub[strings.ToLower(l.Name)] = l.ID
	}
	check := func(what string, want map[string]string) {
		t.Helper()
		got := s.peerTitles(t)
		for key, lib := range want {
			if ti := got[key]; ti == nil || !slices.Equal(ti.Common().Libraries, []string{pub[lib]}) {
				t.Errorf("%s: %s is %+v, want it in %s", what, key, ti, lib)
			}
		}
		if len(got) != len(want) {
			t.Errorf("%s: kept %v", what, keysOf(got))
		}
	}
	film := "one"
	if pub["two"] < pub["one"] {
		film = "two"
	}
	check("a film in two libraries", map[string]string{"movie/tmdb/1": film, "movie/tmdb/1/x/a": "one", "movie/tmdb/1/x/b": "two"})
	if _, err := s.b.eng.Play(ctx, s.onB.ID, msfp.PlayRequest{Title: "movie/tmdb/1/x/b"}); err != nil {
		t.Errorf("an extra of the second library: %v", err)
	}
	if _, err := s.b.eng.Play(ctx, s.onB.ID, msfp.PlayRequest{Title: "movie/tmdb/1/x/c"}); !errors.Is(err, msfp.ErrNotFound) && !errors.Is(err, msfp.ErrNotPlayable) {
		t.Errorf("an extra held apart from its film: %v", err)
	}
	// Its film moves: a reading of changes tells of the extras too.
	in("movie/tmdb/1", "two", "three")
	s.a.eng.CatalogChanged()
	if _, err := s.b.eng.ReadNow(ctx, s.onB.ID); err != nil {
		t.Fatal(err)
	}
	if x := s.a.exchanges("titles"); !strings.Contains(x[len(x)-1].resBody, `"changes":true`) {
		t.Error("not a reading of changes")
	}
	film = "two"
	if pub["three"] < pub["two"] {
		film = "three"
	}
	check("the film moved", map[string]string{"movie/tmdb/1": film, "movie/tmdb/1/x/b": "two", "movie/tmdb/1/x/c": "three"})
	// The library it plays from withdrawn, though its film stays offered.
	for _, v := range s.a.eng.Playbacks() {
		if v.Title != "movie/tmdb/1/x/b" {
			t.Errorf("playing %+v", v)
		}
	}
	if err := s.a.eng.SetOffers(ctx, s.onA.ID, []string{"one", "three"}); err != nil {
		t.Fatal(err)
	}
	waitAll(s.a)
	if live := s.a.eng.Playbacks(); len(live) != 0 {
		t.Errorf("still playing: %+v", live)
	}
}

// The revisions of a local title's image and of a copy's lyrics travel,
// and a new one alone is a change of the title (OMLP listing 4.3, music
// 3.3).
func TestRevisions(t *testing.T) {
	ctx := context.Background()
	h, local, _ := localHost(t)
	h.libs = []msfp.Library{{ID: "films", Name: "Films"}, {ID: "music", Name: "Music"}}
	track := "track/mb/0c000000-0000-4000-8000-000000000003"
	artist := "artist/local/Ar7"
	h.titles[track] = musicTrack(track, "t")
	h.titles[artist] = &msfp.MusicTitle{TitleCommon: msfp.TitleCommon{Key: artist, Kind: "artist", Libraries: []string{"music"}},
		Name: "The Garage Band", Image: true}
	set := func(rev string) {
		h.mu.Lock()
		h.titles[local].(*msfp.VideoTitle).ImageRevision = rev
		h.titles[artist].(*msfp.MusicTitle).ImageRevision = rev
		c := &h.titles[track].(*msfp.MusicTitle).Copies[0]
		c.Lyrics, c.LyricsRevision = "synced", rev
		h.mu.Unlock()
	}
	set("r1")
	s := newSharing(t, h, msfp.Config{}, msfp.Config{})
	if err := s.a.eng.SetLocal(ctx, s.onA.ID, true); err != nil {
		t.Fatal(err)
	}
	for i, c := range []struct{ rev, want string }{{"r1", "r1"}, {"r2", "r2"}, {"", ""}, {"not one", ""}, {"r3", "r3"}} {
		set(c.rev)
		s.a.eng.CatalogChanged()
		if _, err := s.b.eng.ReadNow(ctx, s.onB.ID); err != nil {
			t.Fatal(err)
		}
		x := s.a.exchanges("titles")
		if changes := strings.Contains(x[len(x)-1].resBody, `"changes":true`); changes != (i > 0) {
			t.Errorf("%q: changes %v", c.rev, changes)
		}
		got := s.peerTitles(t)
		film, act, song := got[local].(*msfp.VideoTitle), got[artist].(*msfp.MusicTitle), got[track].(*msfp.MusicTitle)
		if film.ImageRevision != c.want || act.ImageRevision != c.want || song.Copies[0].LyricsRevision != c.want {
			t.Errorf("%q: kept %q, %q and %q", c.rev, film.ImageRevision, act.ImageRevision, song.Copies[0].LyricsRevision)
		}
	}
}

// A library's name keeps the joiners and the flags of OMLP base 2.1; a
// server's keeps none (MSFP core 9.1).
func TestNamesOfLibrariesAndServers(t *testing.T) {
	h := newFakeHost()
	const name = "می\u200cخواهم \U0001f3f4\U000e0067\U000e0062\U000e0065\U000e006e\U000e0067\U000e007f"
	h.libs = []msfp.Library{{ID: "films", Name: name + "\u202e"}, {ID: "none", Name: "\u200d\u202e"}}
	s := newSharing(t, h, msfp.Config{Name: func() string { return name }}, msfp.Config{})
	libs, err := s.b.eng.TheirLibraries(context.Background(), s.onB.ID)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, l := range libs {
		names = append(names, l.Name)
	}
	slices.Sort(names)
	if !slices.Equal(names, []string{"?", name}) {
		t.Errorf("the libraries' names: %+q", names)
	}
	if p := onlyPeer(t, s.b.eng); p.Name != "میخواهم \U0001f3f4" {
		t.Errorf("the server's name: %+q", p.Name)
	}
}
