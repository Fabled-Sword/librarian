// Package settings is the admin's tuning surface: the values that
// must live in the admin UI, backed by a database row, changeable without a
// restart.
//
// The registry below is the single source of truth for what a setting IS — its
// key, type, default, bounds and help text. The `settings` table holds only
// overrides. A key absent from the table resolves to the default declared here,
// so adding a setting is a Go change and needs no migration.
//
// NOTHING IS CACHED, on purpose. Every read is a query. That is affordable
// because settings are read on human-scale events — a login, an invite, a sweep
// tick — never per request on a hot path, and the one place that could become
// hot (session renewal) is gated behind an interval so it fires at most once a
// minute per session. A cache would buy microseconds and cost correctness the
// moment the service runs more than one replica: an admin changing a value on
// replica A would leave replica B serving the old one until something evicted
// it, which is precisely the "no restart required" promise breaking quietly.
package settings

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/secret"
)

// Kind is a setting's type. It drives both validation and which control the
// admin UI renders, so the two can never disagree about what a field accepts.
type Kind string

const (
	KindDuration Kind = "duration"
	KindInt      Kind = "int"
	// KindFloat is a number with a fraction, such as a share ratio.
	KindFloat  Kind = "float"
	KindBool   Kind = "bool"
	KindString Kind = "string"
	// KindEnum is a closed set, declared in Def.Options. The UI renders a
	// select, so a value outside the set cannot be typed in the first place —
	// and Validate refuses one anyway, because the API is reachable without
	// the UI.
	KindEnum Kind = "enum"
	// KindURL is a web address: empty, or an absolute http or https URL with
	// a host and nothing after it.
	KindURL Kind = "url"
)

// Def declares one setting.
type Def struct {
	Key   string
	Label string
	// Help is behind the field's (?). Write it for the operator
	// deciding what to set, not for a developer reading the struct.
	Help string
	// Warning says what the setting does to files — deletes them, moves them —
	// in one sentence that the screen keeps in sight under the control, where
	// Help is behind a (?). Empty for a setting that touches none.
	Warning string
	Kind    Kind
	Default string
	// Min and Max bound KindDuration and KindInt. Both empty means unbounded.
	// They are enforced on WRITE rather than on read: a value the UI accepted
	// but the service cannot use is a restart-to-recover bug, and the whole
	// point of this package is that no setting needs a restart.
	Min string
	Max string
	// Options is the permitted set for KindEnum.
	Options []string
	// Secret marks a value that must never travel back out.
	//
	// Store.All() returns an empty Value and HasValue=true for these, so the
	// admin screen can say "configured — replace it" without the credential
	// passing through a page, a network tab, or a screenshot. Reading one is
	// Store.Get, which only the code that USES it calls.
	//
	// The same shape as providers.api_key, and for the same
	// reason: the operator needs to know whether a secret is present, not to
	// have it echoed at them.
	Secret bool
}

// Keys. Referenced by callers rather than typed as literals, so a rename is a
// compile error instead of a silent fallback to the default.
const (
	KeySessionTTL         = "auth.session_ttl"
	KeySessionTTLExtended = "auth.session_ttl_extended"
	KeyInviteTTL          = "auth.invite_ttl"

	// KeyTrustedProxyHops is how many proxies in front of the server are
	// believed about where a request came from.
	KeyTrustedProxyHops = "network.trusted_proxy_hops"
	// KeyPublicURL is the address people reach this server at, which links
	// sent by email are built from.
	KeyPublicURL = "network.public_url"
	// KeyServeMbps is the ceiling on what the server sends to listeners —
	// streams, book downloads and the app — together.
	KeyServeMbps = "network.serve_mbps"

	// Failed sign-ins from one address: how many, in how long, block it for
	// how long.
	KeyBlockAfter  = "auth.block_after"
	KeyBlockWindow = "auth.block_window"
	KeyBlockFor    = "auth.block_for"

	KeyScanConcurrency = "scan.max_concurrent"
	KeyScanInterval    = "scan.interval"

	// How long the daily tidy keeps each kind of history.
	KeyTidyScans     = "tidy.scans"
	KeyTidySettled   = "tidy.settled"
	KeyTidyHistory   = "tidy.history"
	KeyTidyHardcover = "tidy.hardcover_sent"
	KeyTidyCalls     = "tidy.provider_calls"

	KeySMTPHost     = "email.smtp_host"
	KeySMTPPort     = "email.smtp_port"
	KeySMTPSecurity = "email.smtp_security"
	KeySMTPUsername = "email.smtp_username"
	KeySMTPPassword = "email.smtp_password"
	KeyMailFrom     = "email.from_address"
	KeyMailFromName = "email.from_name"

	// The public client id of this server's app on Hardcover, which readers
	// sign in to with the OAuth device grant. Public by design — a
	// "Mobile, desktop, or CLI" app has no secret — so not marked Secret.
	KeyHardcoverClientID = "hardcover.client_id"
)

// SMTP security modes.
const (
	// SecurityStartTLS connects in the clear and upgrades. Port 587's
	// convention and the right default for almost every provider.
	SecurityStartTLS = "starttls"
	// SecurityImplicit wraps the connection in TLS from the first byte. Port
	// 465.
	SecurityImplicit = "implicit"
	// SecurityNone is plaintext, for a relay on localhost or a trusted LAN.
	// Offered because refusing it would push people to a worse workaround, and
	// named honestly rather than "insecure" — a relay on the same host is a
	// reasonable thing to have.
	SecurityNone = "none"
)

// Registry is every setting the service understands.
var Registry = []Def{
	{
		Key:   KeyScanInterval,
		Label: "Scan every",
		Help: "How often each library folder is walked whole on its own. A book copied into a folder " +
			"appears at the next walk: at a day, within a day, or at once when you press Scan. Every " +
			"walk opens each file to read its tags, so walking less often is gentler on the disks. Set " +
			"it to 0 to turn the schedule off and scan only when you press the button.",
		Kind: KindDuration,
		// A DAY. An incremental walk is not seconds of stat calls: it opens
		// every file to read tags and probe, often over a network share.
		Default: "24h",
		Min:     "0s",
		Max:     "168h",
	},
	{
		Key:   KeyScanConcurrency,
		Label: "Scans at once",
		Help: "How many folders may be scanned at the same time. Scanning reads and hashes every file, " +
			"so two scans of one disk finish later than the same two run in sequence. Raise it only if " +
			"your library folders live on different drives.",
		Kind:    KindInt,
		Default: "1",
		Min:     "1",
		Max:     "8",
	},
	{
		Key:     KeySessionTTL,
		Label:   "Session lifetime",
		Help:    "How long a browser stays signed in without choosing “remember me”. Sessions renew as they are used, so this is an idle limit rather than a hard cap.",
		Kind:    KindDuration,
		Default: "168h", // 7 days — a week of not signing in again, short enough that a forgotten session on a shared machine expires.
		Min:     "5m",
		Max:     "8760h",
	},
	{
		Key:     KeySessionTTLExtended,
		Label:   "Session lifetime (remember me)",
		Help:    "How long a browser stays signed in when “remember me” is ticked. This is the one people set to months; it is a separate value so raising it does not also weaken every ordinary session.",
		Kind:    KindDuration,
		Default: "2160h", // 90 days.
		Min:     "1h",
		Max:     "8760h",
	},
	{
		Key:     KeyInviteTTL,
		Label:   "Invite lifetime",
		Help:    "How long a new invite stays valid. Existing invites keep the expiry they were issued with — changing this affects the next one, not the ones already sent.",
		Kind:    KindDuration,
		Default: "168h", // 7 days.
		Min:     "1h",
		Max:     "8760h",
	},
	{
		Key:   KeyTrustedProxyHops,
		Label: "Proxies in front of this server",
		Help: "How many proxies a request passes through before it reaches Fabled Librarian. The server " +
			"believes that many of them about who sent the request, and nothing further: it is the address " +
			"sign-in limits and blocks are kept by, and how the server knows a request came over HTTPS. " +
			"1 is one proxy, such as Traefik, Caddy or nginx. 2 is Cloudflare in front of that proxy; a " +
			"request from your own network that reaches the proxy without Cloudflare is still read right. 0 is " +
			"nothing in front, so the forwarding headers are never believed. Too low and every person " +
			"shares the proxy's address; too high and anyone can claim to be anyone. Check it below: the " +
			"address shown for you should be your own.",
		Kind: KindInt,
		// ONE: Librarian never terminates TLS itself,
		// so on any real deployment something sits in front of it.
		Default: "1",
		Min:     "0",
		Max:     "10",
	},
	// THE DAILY TIDY: how long each kind of history is kept. What a later
	// decision reads is never trimmed at all; internal/tidy and
	// queries/tidy.sql say what.
	{
		Key:     KeyTidyScans,
		Label:   "Keep finished scans for",
		Help:    "The list of past scans under Maintenance. Each folder's latest scan is always kept.",
		Kind:    KindDuration,
		Default: "2160h",
		Min:     "24h",
		Max:     "87600h",
	},
	{
		Key:   KeyTidySettled,
		Label: "Keep settled alerts for",
		Help: "Metadata and grouping questions the server settled on its own. Every answer you gave " +
			"yourself is kept, so the same question is not asked again.",
		Kind:    KindDuration,
		Default: "4320h",
		Min:     "24h",
		Max:     "87600h",
	},
	{
		Key:     KeyTidyHistory,
		Label:   "Keep filing history for",
		Help:    "The folder moves filing made: the history behind why a book is where it is.",
		Kind:    KindDuration,
		Default: "8760h",
		Min:     "24h",
		Max:     "87600h",
	},
	{
		Key:   KeyTidyHardcover,
		Label: "Keep what was sent to Hardcover for",
		Help: "Reading updates already sent to Hardcover, shown on each reader's sync list. Anything " +
			"still waiting to go is kept.",
		Kind:    KindDuration,
		Default: "720h",
		Min:     "24h",
		Max:     "87600h",
	},
	{
		Key:     KeyTidyCalls,
		Label:   "Keep daily provider call counts for",
		Help:    "How many calls were made to each metadata provider each day. Today's is always kept.",
		Kind:    KindDuration,
		Default: "2160h",
		Min:     "24h",
		Max:     "87600h",
	},
	{
		Key:   KeyServeMbps,
		Label: "Send to listeners at most (Mbit/s)",
		Help: "The most this server sends at once, in megabits a second, shared by everyone listening, " +
			"reading or downloading a book to keep. It stops the server taking your whole internet " +
			"connection, so everything else on your network keeps working while someone listens. One " +
			"listener needs far less: most audiobooks play at 0.064 to 0.128. What the limit costs is " +
			"time to save a whole book for offline listening: about 13 minutes for a 500 MB book at 5. " +
			"It applies on your own network too. Set it to 0 for no limit.",
		Kind: KindFloat,
		// FIVE: an eighth of the home uplink
		// that a single listener filled at 44 Mbit/s, and still room for
		// dozens of books playing at once.
		Default: "5",
		Min:     "0",
		Max:     "1000",
	},
	{
		Key:   KeyPublicURL,
		Label: "Public address",
		Help: "The address people use to reach this server, such as https://library.example.com. " +
			"An invite sent by email links here. It fills itself in the first time an admin opens " +
			"this site over https through the proxy, so change it only if the address changes. " +
			"Until it is known, invites are not emailed: an email has to point at the address you " +
			"use, not whatever address a request happened to name. The link shown when you create " +
			"an invite works either way.",
		Kind:    KindURL,
		Default: "",
	},
	{
		Key:   KeyBlockAfter,
		Label: "Wrong passwords before an address is blocked",
		Help: "How many failed sign-ins from one address, within the time below, before that address may " +
			"not sign in at all for a while. A blocked address is told only that the password is wrong, so " +
			"whoever is guessing cannot tell they have been stopped. People already signed in there, and the " +
			"phone app, carry on as before. Somebody locked out can be let back in from the list below.",
		Kind: KindInt,
		// TEN: a person who has forgotten a password gives up, or asks,
		// long before ten; a script guessing gets ten tries an hour.
		Default: "10",
		Min:     "3",
		Max:     "100",
	},
	{
		Key:     KeyBlockWindow,
		Label:   "Counted over",
		Help:    "The time the wrong passwords above are counted over. A quiet spell this long starts the count again.",
		Kind:    KindDuration,
		Default: "15m",
		Min:     "1m",
		Max:     "24h",
	},
	{
		Key:     KeyBlockFor,
		Label:   "Blocked for",
		Help:    "How long a blocked address may not sign in. Unblocking it below lets it in at once.",
		Kind:    KindDuration,
		Default: "1h",
		Min:     "1m",
		Max:     "720h",
	},

	// ---------- email ----------
	//
	// ALL OPTIONAL, and the empty defaults are the point. With no host set the
	// service simply does not send mail, and invites still work — the admin
	// copies the link. An invite system that could not issue an invite without
	// a mail server would be exactly the coupling this project keeps refusing.
	{
		Key:     KeySMTPHost,
		Label:   "SMTP server",
		Help:    "Leave empty to disable email entirely. Invites still work without it — you copy the link and send it yourself.",
		Kind:    KindString,
		Default: "",
	},
	{
		Key:     KeySMTPPort,
		Label:   "Port",
		Help:    "587 for STARTTLS, 465 for implicit TLS, 25 for an unauthenticated local relay.",
		Kind:    KindInt,
		Default: "587",
		Min:     "1",
		Max:     "65535",
	},
	{
		Key:     KeySMTPSecurity,
		Label:   "Encryption",
		Help:    "STARTTLS suits almost every provider. Use implicit TLS on port 465, or none only for a relay on this machine.",
		Kind:    KindEnum,
		Default: SecurityStartTLS,
		Options: []string{SecurityStartTLS, SecurityImplicit, SecurityNone},
	},
	{
		Key:     KeySMTPUsername,
		Label:   "Username",
		Help:    "Leave empty if the server does not require authentication.",
		Kind:    KindString,
		Default: "",
	},
	{
		Key:     KeySMTPPassword,
		Label:   "Password",
		Help:    "Stored write-only. Once saved it is never shown again — paste a new one to replace it.",
		Kind:    KindString,
		Default: "",
		Secret:  true,
	},
	{
		Key:     KeyMailFrom,
		Label:   "From address",
		Help:    "The address mail appears to come from. Many providers reject a From that is not an account they own.",
		Kind:    KindString,
		Default: "",
	},
	{
		Key:     KeyMailFromName,
		Label:   "From name",
		Help:    "The display name beside the address.",
		Kind:    KindString,
		Default: "Fabled Librarian",
	},
	{
		Key:   KeyHardcoverClientID,
		Label: "Hardcover app client ID",
		Help:  "From the app you register for Fabled Librarian on Hardcover. Empty means readers can only connect by pasting a personal token.",
		Kind:  KindString,
	},
}

// ErrUnknownKey is returned for a key not in the Registry. It is deliberately
// distinct from "no override stored": an unknown key is a programming error or
// a stale API caller, while a missing row is the ordinary case.
var ErrUnknownKey = errors.New("settings: unknown key")

func lookup(key string) (Def, bool) {
	for _, d := range Registry {
		if d.Key == key {
			return d, true
		}
	}
	return Def{}, false
}

// Store reads and writes settings.
type Store struct {
	q      *dbq.Queries
	logger *slog.Logger
	// box seals the settings marked Secret in the table (SealSecrets).
	box *secret.Box
}

func New(q *dbq.Queries, logger *slog.Logger) *Store {
	if logger == nil {
		logger = slog.Default()
	}
	return &Store{q: q, logger: logger}
}

// SealSecrets has the settings marked Secret stored sealed with box, and
// opened again on Get. It returns the Store, so it reads as part of making it.
func (s *Store) SealSecrets(box *secret.Box) *Store {
	s.box = box
	return s
}

// SecretKeys are the settings marked Secret: the ones stored sealed.
func SecretKeys() []string {
	var keys []string
	for _, def := range Registry {
		if def.Secret {
			keys = append(keys, def.Key)
		}
	}
	return keys
}

// Getter is the one read a setting needs. *dbq.Queries satisfies it, so a
// package holding the queries rather than a Store resolves a setting the same
// way (DurationFrom) instead of writing the default-and-parse out again.
type Getter interface {
	GetSetting(ctx context.Context, key string) (string, error)
}

// Get returns the effective value: the stored override if there is one, the
// registry default otherwise.
func (s *Store) Get(ctx context.Context, key string) (string, error) {
	v, err := getFrom(ctx, s.q, key)
	if err != nil {
		return "", err
	}
	if def, _ := lookup(key); def.Secret {
		if v, err = s.box.Open(v, key); err != nil {
			return "", fmt.Errorf("settings: open %s: %w", key, err)
		}
	}
	return v, nil
}

func getFrom(ctx context.Context, q Getter, key string) (string, error) {
	def, ok := lookup(key)
	if !ok {
		return "", fmt.Errorf("%w: %s", ErrUnknownKey, key)
	}
	v, err := q.GetSetting(ctx, key)
	if errors.Is(err, pgx.ErrNoRows) {
		return def.Default, nil
	}
	if err != nil {
		return "", fmt.Errorf("settings: read %s: %w", key, err)
	}
	return v, nil
}

// Duration resolves a KindDuration setting.
//
// A stored value that will not parse falls back to the default and logs at
// WARN rather than failing the caller. Validation on write means this should be
// unreachable; if it is ever reached, the cause is someone editing the table by
// hand, and refusing to authenticate anybody is a far worse answer to that than
// carrying on with the documented default and saying so.
func (s *Store) Duration(ctx context.Context, key string) (time.Duration, error) {
	return DurationFrom(ctx, s.q, key, s.logger)
}

// DurationFrom is Duration for a caller holding the queries, not a Store.
func DurationFrom(ctx context.Context, q Getter, key string, logger *slog.Logger) (time.Duration, error) {
	if logger == nil {
		logger = slog.Default()
	}
	raw, err := getFrom(ctx, q, key)
	if err != nil {
		return 0, err
	}
	d, perr := time.ParseDuration(raw)
	if perr != nil {
		def, _ := lookup(key)
		fallback, _ := time.ParseDuration(def.Default)
		logger.Warn("settings: stored value is not a duration; using default",
			"key", key, "stored", raw, "default", def.Default)
		return fallback, nil
	}
	return d, nil
}

// Int reads a whole-number setting.
//
// Same shape and same forgiveness as Duration: a value that will not parse
// falls back to the registry's default with a warning rather than failing the
// caller. Validation on write should make that unreachable, and a hand-edited
// table is a better thing to survive than to die on.
func (s *Store) Int(ctx context.Context, key string) (int, error) {
	raw, err := s.Get(ctx, key)
	if err != nil {
		return 0, err
	}
	n, perr := strconv.Atoi(raw)
	if perr != nil {
		def, _ := lookup(key)
		fallback, _ := strconv.Atoi(def.Default)
		s.logger.Warn("settings: stored value is not a number; using default",
			"key", key, "stored", raw, "default", def.Default)
		return fallback, nil
	}
	return n, nil
}

// Float reads a number with a fraction, with Int's forgiveness.
func (s *Store) Float(ctx context.Context, key string) (float64, error) {
	return FloatFrom(ctx, s.q, key, s.logger)
}

// FloatFrom is Float for a caller holding the queries, not a Store.
func FloatFrom(ctx context.Context, q Getter, key string, logger *slog.Logger) (float64, error) {
	if logger == nil {
		logger = slog.Default()
	}
	raw, err := getFrom(ctx, q, key)
	if err != nil {
		return 0, err
	}
	f, perr := strconv.ParseFloat(raw, 64)
	if perr != nil {
		def, _ := lookup(key)
		fallback, _ := strconv.ParseFloat(def.Default, 64)
		logger.Warn("settings: stored value is not a number; using default",
			"key", key, "stored", raw, "default", def.Default)
		return fallback, nil
	}
	return f, nil
}

// Bool reads a switch.
//
// Same shape and same forgiveness as Duration and Int. ParseBool accepts the
// spellings a hand-edited row is likely to hold ("1", "t", "TRUE"), and
// anything else falls back to the registry default with a warning rather than
// failing the caller — which for a switch matters more than for a number,
// because the caller is usually deciding whether to do something.
func (s *Store) Bool(ctx context.Context, key string) (bool, error) {
	raw, err := s.Get(ctx, key)
	if err != nil {
		return false, err
	}
	b, perr := strconv.ParseBool(raw)
	if perr != nil {
		def, _ := lookup(key)
		fallback, _ := strconv.ParseBool(def.Default)
		s.logger.Warn("settings: stored value is not a true/false; using default",
			"key", key, "stored", raw, "default", def.Default)
		return fallback, nil
	}
	return b, nil
}

// Set validates and stores an override. userID may be a zero pgtype.UUID for a
// change the service made on its own behalf.
func (s *Store) Set(ctx context.Context, key, value string, userID pgtype.UUID) error {
	def, ok := lookup(key)
	if !ok {
		return fmt.Errorf("%w: %s", ErrUnknownKey, key)
	}
	if err := Validate(def, value); err != nil {
		return err
	}
	if def.Secret {
		sealed, err := s.box.Seal(value, key)
		if err != nil {
			return fmt.Errorf("settings: seal %s: %w", key, err)
		}
		value = sealed
	}
	_, err := s.q.SetSetting(ctx, dbq.SetSettingParams{
		Key:             key,
		Value:           value,
		UpdatedByUserID: userID,
	})
	if err != nil {
		return fmt.Errorf("settings: write %s: %w", key, err)
	}
	return nil
}

// Reset removes an override, returning the setting to its built-in default.
func (s *Store) Reset(ctx context.Context, key string) error {
	if _, ok := lookup(key); !ok {
		return fmt.Errorf("%w: %s", ErrUnknownKey, key)
	}
	if err := s.q.DeleteSetting(ctx, key); err != nil {
		return fmt.Errorf("settings: delete %s: %w", key, err)
	}
	return nil
}

// Resolved is one setting as the admin screen needs to show it: what it is,
// what it is set to, and whether that is an override or the built-in default.
type Resolved struct {
	Def
	Value string
	// IsDefault says the value came from the Registry rather than the table.
	// The admin screen needs it to render "default" next to a field and to
	// offer a Reset only where there is something to reset.
	IsDefault bool
	// HasValue is the ONLY thing All() reports about a secret. Value is empty
	// for those, whatever is stored — the screen shows "configured" and offers
	// to replace, never to reveal.
	HasValue  bool
	UpdatedAt *time.Time
	UpdatedBy string
}

// All returns every setting in the Registry with its effective value, in one
// query rather than one per key.
func (s *Store) All(ctx context.Context) ([]Resolved, error) {
	rows, err := s.q.ListSettings(ctx)
	if err != nil {
		return nil, fmt.Errorf("settings: list: %w", err)
	}
	overrides := make(map[string]dbq.ListSettingsRow, len(rows))
	for _, r := range rows {
		overrides[r.Key] = r
	}

	// Driven by the Registry, not by the table: a row for a key that no longer
	// exists in the code must not appear as a setting the operator can edit.
	out := make([]Resolved, 0, len(Registry))
	for _, def := range Registry {
		r := Resolved{Def: def, Value: def.Default, IsDefault: true}
		r.HasValue = def.Default != ""
		if row, ok := overrides[def.Key]; ok {
			r.Value = row.Value
			r.IsDefault = false
			r.HasValue = row.Value != ""
			if row.UpdatedAt.Valid {
				t := row.UpdatedAt.Time
				r.UpdatedAt = &t
			}
			if row.UpdatedByName != nil {
				r.UpdatedBy = *row.UpdatedByName
			}
		}
		if def.Secret {
			// The value never leaves through this call, and neither does the
			// default — a secret with a non-empty default would be a shipped
			// credential, so blanking both is the safe shape even though no
			// such default exists today.
			r.Value = ""
			r.Default = ""
		}
		out = append(out, r)
	}
	return out, nil
}

// Validate checks a candidate value against a Def. Exported so the API layer
// can reject a bad value with a useful message before anything is written.
func Validate(def Def, value string) error {
	switch def.Kind {
	case KindDuration:
		d, err := time.ParseDuration(value)
		if err != nil {
			return fmt.Errorf("%s: not a duration (try 30m, 12h, 168h): %q", def.Key, value)
		}
		if def.Min != "" {
			lo, _ := time.ParseDuration(def.Min)
			if d < lo {
				return fmt.Errorf("%s: must be at least %s", def.Key, def.Min)
			}
		}
		if def.Max != "" {
			hi, _ := time.ParseDuration(def.Max)
			if d > hi {
				return fmt.Errorf("%s: must be at most %s", def.Key, def.Max)
			}
		}
	case KindInt:
		n, err := strconv.Atoi(value)
		if err != nil {
			return fmt.Errorf("%s: not a whole number: %q", def.Key, value)
		}
		if def.Min != "" {
			lo, _ := strconv.Atoi(def.Min)
			if n < lo {
				return fmt.Errorf("%s: must be at least %s", def.Key, def.Min)
			}
		}
		if def.Max != "" {
			hi, _ := strconv.Atoi(def.Max)
			if n > hi {
				return fmt.Errorf("%s: must be at most %s", def.Key, def.Max)
			}
		}
	case KindFloat:
		f, err := strconv.ParseFloat(value, 64)
		if err != nil {
			return fmt.Errorf("%s: not a number: %q", def.Key, value)
		}
		if def.Min != "" {
			lo, _ := strconv.ParseFloat(def.Min, 64)
			if f < lo {
				return fmt.Errorf("%s: must be at least %s", def.Key, def.Min)
			}
		}
		if def.Max != "" {
			hi, _ := strconv.ParseFloat(def.Max, 64)
			if f > hi {
				return fmt.Errorf("%s: must be at most %s", def.Key, def.Max)
			}
		}
	case KindBool:
		if _, err := strconv.ParseBool(value); err != nil {
			return fmt.Errorf("%s: not true or false: %q", def.Key, value)
		}
	case KindString:
		// Deliberately permissive: these hold hostnames, usernames and display
		// names, and a regex guessing at what those may contain would reject
		// somebody's valid configuration. The bound stops a value that could
		// not be a setting.
		if len(value) > 2000 {
			return fmt.Errorf("%s: too long", def.Key)
		}
	case KindURL:
		if value == "" {
			return nil
		}
		if err := checkURL(value); err != nil {
			return fmt.Errorf("%s: %w", def.Key, err)
		}
	case KindEnum:
		if !slices.Contains(def.Options, value) {
			return fmt.Errorf("%s: must be one of %s", def.Key, strings.Join(def.Options, ", "))
		}
	default:
		return fmt.Errorf("%s: unknown setting kind %q", def.Key, def.Kind)
	}
	return nil
}

// checkURL accepts an address people can be sent to: http or https, a host,
// and no path, query, fragment or password — the server is served from the
// root, so anything after the host would only make every link wrong.
func checkURL(value string) error {
	u, err := url.Parse(value)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("not a web address (try https://library.example.com): %q", value)
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" || strings.Trim(u.Path, "/") != "" {
		return fmt.Errorf("just the address, with nothing after it (try %s://%s): %q", u.Scheme, u.Host, value)
	}
	return nil
}
