// Package cast is what a speaker needs to play a book the phone hands it:
// a link it can fetch with no session, and audio it can play.
//
// A Sonos or UPnP renderer fetches the URL it is given and nothing else — it
// cannot carry the reader's cookie or bearer token — so the authority travels
// in the link. A link names one file, one reader and one speed, and expires;
// the server checks the signature before it looks anything up, and then reads
// the file AS THAT READER, so the sharing ACL still decides.
//
// A link names a file, the reader and an expiry. The reader is in the link
// because libraries are shared per person; and a link lives as long as the
// book takes to hear, because one file can run twenty hours and a speaker asks
// for it again by Range on every seek.
package cast

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"math"
	"strconv"
	"time"
)

// Claim is what a link grants.
type Claim struct {
	File  string // the media file's id
	User  string // the reader the file is read as
	Speed string // as Speed formats it, so the signed text has one spelling
	// Exp is when the link stops working, in Unix seconds.
	Exp int64
}

var (
	ErrExpired  = errors.New("cast: the link has expired")
	ErrBadToken = errors.New("cast: the link's signature does not match")
)

// Sign is the token for c: HMAC-SHA256 over its fields, in hex.
func Sign(secret []byte, c Claim) string {
	m := hmac.New(sha256.New, secret)
	m.Write([]byte(c.File + "|" + c.User + "|" + c.Speed + "|" + strconv.FormatInt(c.Exp, 10)))
	return hex.EncodeToString(m.Sum(nil))
}

// Verify says whether token grants c at now. Expiry is checked first, so an
// old link says so rather than reading as tampered with.
func Verify(secret []byte, c Claim, token string, now time.Time) error {
	if now.Unix() >= c.Exp {
		return ErrExpired
	}
	want, err := hex.DecodeString(Sign(secret, c))
	if err != nil {
		return ErrBadToken
	}
	got, err := hex.DecodeString(token)
	if err != nil || !hmac.Equal(got, want) {
		return ErrBadToken
	}
	return nil
}

// The speeds a speaker can be given. atempo takes 0.5 to 100; the floor is
// also what keeps a rendered part under WAV's 4 GiB (see PartSeconds).
const (
	MinSpeed = 0.5
	MaxSpeed = 4.0
)

// Speed is v clamped and rounded to the hundredth, in its one spelling: "1",
// "1.25", "1.5". A NaN or a zero is 1×.
func Speed(v float64) string {
	if math.IsNaN(v) || v <= 0 {
		v = 1
	}
	v = math.Round(math.Min(math.Max(v, MinSpeed), MaxSpeed)*100) / 100
	return strconv.FormatFloat(v, 'f', -1, 64)
}

// SpeedValue is the number a Speed spelling stands for, or 1 for one that is
// not a number.
func SpeedValue(s string) float64 {
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || v <= 0 {
		return 1
	}
	return v
}

const (
	// lifetimeSlack is the pauses, the rewinds and the evening it was left
	// on hold, on top of the listening itself. It is also the least a link
	// lives: a book with a minute left still gets the evening.
	lifetimeSlack = 12 * time.Hour
	// maxLifetime bounds a link however long the book.
	maxLifetime = 7 * 24 * time.Hour
)

// Lifetime is how long a link should live for a book with secondsLeft still
// to hear at speed: the listening, then slack, up to the bound. A fixed six
// hours would end in the middle of a long file.
func Lifetime(secondsLeft, speed float64) time.Duration {
	if math.IsNaN(secondsLeft) || secondsLeft < 0 {
		secondsLeft = 0
	}
	listening := time.Duration(secondsLeft / math.Max(speed, MinSpeed) * float64(time.Second))
	return min(listening+lifetimeSlack, maxLifetime)
}
