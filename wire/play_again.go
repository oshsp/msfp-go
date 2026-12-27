package wire

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"time"
)

// A play sent again (OMLP playing 2.3): a caller that got no answer sends
// the same request again, with the same requestId, and never gets a
// second playback. The owning server remembers the requestId of each
// playback it starts, per caller.

// RequestKept is how long a requestId is remembered after its playback
// ended.
const RequestKept = time.Hour

// known are the members of a JSON object OMLP's play knows, and those of
// the objects and arrays of objects they hold; nil for a value with none.
type known map[string]known

var (
	targetsKnown = known{"videoCodec": nil, "maxHeight": nil, "maxBitrateKbps": nil, "audioCodec": nil,
		"audioChannels": nil, "range": nil, "burnSubtitle": nil}
	playKnown = func() known {
		k := known{"queue": {"title": nil, "versionId": nil, "delivery": nil, "mediaType": nil, "transcode": targetsKnown}}
		for _, m := range playMembers {
			k[m] = nil
		}
		k["transcode"] = targetsKnown
		k["capabilities"] = known{"files": nil, "segments": nil, "subtitles": nil,
			"video": {"codec": nil, "codecs": nil, "maxWidth": nil, "maxHeight": nil, "maxFps": nil, "maxBitDepth": nil,
				"transfers": nil, "hdr": nil, "dv": nil, "interlaced": nil, "maxRefFrames": nil, "threeD": nil},
			"audio": {"codec": nil, "codecs": nil, "maxChannels": nil, "objects": nil, "maxSampleRate": nil, "maxBitDepth": nil}}
		return k
	}()
)

// only keeps of a JSON value the members k knows, at every level.
func (k known) only(v any) any {
	if k == nil {
		return v
	}
	switch v := v.(type) {
	case map[string]any:
		out := map[string]any{}
		for name, val := range v {
			if inner, ok := k[name]; ok {
				out[name] = inner.only(val)
			}
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, e := range v {
			out[i] = k.only(e)
		}
		return out
	}
	return v
}

// PlayDigest tells two requests of play apart: the same text for two that
// have the same known members with the same values, whatever their order,
// white space and unknown members (OMLP playing 2.3). A member written
// with its default isn't one left out. "" for a body that isn't a JSON
// object.
func PlayDigest(body []byte) string {
	o, err := requestObject(body, nil)
	if err != nil {
		return ""
	}
	b, err := json.Marshal(playKnown.only(map[string]any(o))) // its members sorted
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// RememberedPlay is what an owning server keeps of a playback it started
// under a requestId: its request's PlayDigest, and when it ended, if it
// did.
type RememberedPlay struct {
	Digest  string
	Ended   bool
	EndedAt time.Time
}

// Forgotten says whether the requestId of r is remembered no more: its
// playback ended RequestKept ago.
func (r RememberedPlay) Forgotten(now time.Time) bool {
	return r.Ended && now.Sub(r.EndedAt) >= RequestKept
}

// Again is the answer to a request of the same caller with the requestId
// of r, not Forgotten: nil, the answer its playback was started with, for
// the same request while it is live; a *PlayRefusal, 410 playback-stopped
// once it has ended, and 400 for another request, live or not.
func (r RememberedPlay) Again(digest string) error {
	switch {
	case digest != r.Digest:
		return badPlay("another request with the requestId of an earlier one")
	case r.Ended:
		return &PlayRefusal{410, ProblemStopped, "the playback of this requestId has ended"}
	}
	return nil
}
