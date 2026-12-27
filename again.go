package msfp

import (
	"context"
	"net/http"
	"time"

	"github.com/oshsp/msfp-go/wire"
)

// A play sent again, on the owning side (OMLP playing 2.3, MSFP core 8.3):
// a peer that got no answer sends its request again with the same
// requestId, signed anew, and gets the answer of the playback it started,
// never a second one. Requests are remembered in memory, as playbacks are.

// askedKey is a peer's requestId. The peer is the pairing: its requests
// are remembered across a change of its key.
type askedKey struct{ peer, requestID string }

// askedPlay is a play that came with a requestId: done is closed once it
// is answered, and until then only its own goroutine reads the rest, but
// what plays.mu guards. A play that started nothing is forgotten.
type askedPlay struct {
	wire.RememberedPlay
	done   chan struct{}
	pb     *playback
	answer response // its 200, ticket included, while its playback is live
}

// end notes that its playback ended: its answer is worth nothing now.
// Under plays.mu; nil for a play without a requestId.
func (a *askedPlay) end(now time.Time) {
	if a != nil {
		a.Ended, a.EndedAt, a.answer, a.pb = true, now, response{}, nil
	}
}

// playOnce answers a peer's play with start's answer, or, when it comes
// with the requestId of an earlier one, as wire.RememberedPlay.Again says:
// the same answer, with nothing started, counted, replaced or kept alive;
// or a refusal. Of two that come together, the second waits for the
// first's answer.
func (e *Engine) playOnce(ctx context.Context, peer, requestID string, body []byte, start func(*askedPlay) response) response {
	if requestID == "" {
		return start(nil)
	}
	key, digest := askedKey{peer, requestID}, wire.PlayDigest(body)
	ps := &e.plays
	for {
		ps.mu.Lock()
		first := ps.asked[key]
		if first == nil || first.Forgotten(e.now()) {
			break
		}
		ps.mu.Unlock()
		select {
		case <-first.done:
		case <-ctx.Done():
			return refuse(probServerBusy)
		}
		ps.mu.Lock()
		if ps.asked[key] != first {
			// Refused, so not remembered: this one is new.
			ps.mu.Unlock()
			continue
		}
		pb := first.pb
		ps.mu.Unlock()
		if pb != nil {
			e.endIfDue(pb) // an ending due, not noticed yet
		}
		ps.mu.Lock()
		err, answer := first.Again(digest), first.answer
		ps.mu.Unlock()
		if err != nil {
			return refusalOf(err)
		}
		return answer
	}
	a := &askedPlay{RememberedPlay: wire.RememberedPlay{Digest: digest}, done: make(chan struct{})}
	if ps.asked == nil {
		ps.asked = map[askedKey]*askedPlay{}
	}
	ps.asked[key] = a
	ps.mu.Unlock()
	var out response
	defer func() {
		ps.mu.Lock()
		switch {
		case out.status != http.StatusOK:
			delete(ps.asked, key)
		case !a.Ended: // it may have ended already
			a.answer = out
		}
		ps.mu.Unlock()
		close(a.done)
	}()
	out = start(a)
	return out
}
