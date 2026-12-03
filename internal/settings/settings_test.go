package settings

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
)

func TestEveryRegistryDefaultIsValid(t *testing.T) {
	// The load-bearing test in this package. A default that fails its own
	// validation is a setting nobody can ever save without first changing it,
	// and the failure only surfaces the day an operator opens the form.
	for _, def := range Registry {
		if err := Validate(def, def.Default); err != nil {
			t.Errorf("%s: default %q is not valid: %v", def.Key, def.Default, err)
		}
	}
}

func TestRegistryKeysAreUnique(t *testing.T) {
	seen := map[string]bool{}
	for _, def := range Registry {
		if seen[def.Key] {
			// lookup() returns the first match, so a duplicate key means one of
			// the two definitions is silently unreachable.
			t.Errorf("duplicate key %q", def.Key)
		}
		seen[def.Key] = true
	}
}

func TestValidateEnforcesBounds(t *testing.T) {
	def := Def{Key: "test.window", Kind: KindDuration, Default: "15m", Min: "1m", Max: "24h"}

	tests := []struct {
		value   string
		wantErr bool
	}{
		{"15m", false},
		{"1m", false},  // the floor itself is allowed
		{"24h", false}, // and the ceiling
		{"30s", true},  // under the floor
		{"48h", true},  // over the ceiling
		{"", true},     // not a duration
		{"soon", true}, // not a duration
		{"15", true},   // no unit — time.ParseDuration rejects this, and it is the likeliest typo
	}
	for _, tc := range tests {
		err := Validate(def, tc.value)
		if (err != nil) != tc.wantErr {
			t.Errorf("Validate(%q): err=%v, wantErr=%v", tc.value, err, tc.wantErr)
		}
	}
}

func TestValidateBoolAndInt(t *testing.T) {
	b := Def{Key: "test.flag", Kind: KindBool, Default: "false"}
	if err := Validate(b, "true"); err != nil {
		t.Errorf("true rejected: %v", err)
	}
	if err := Validate(b, "yes"); err == nil {
		t.Error("\"yes\" was accepted as a bool")
	}

	i := Def{Key: "test.count", Kind: KindInt, Default: "5", Min: "1", Max: "10"}
	if err := Validate(i, "5"); err != nil {
		t.Errorf("5 rejected: %v", err)
	}
	if err := Validate(i, "0"); err == nil {
		t.Error("0 was accepted below a floor of 1")
	}
	if err := Validate(i, "5.5"); err == nil {
		t.Error("5.5 was accepted as a whole number")
	}
}

// The public address is the one an emailed link points at: a value
// that would make every link wrong is refused on save.
func TestValidateURL(t *testing.T) {
	def, ok := lookup(KeyPublicURL)
	if !ok {
		t.Fatalf("%s is not in the registry", KeyPublicURL)
	}
	for _, v := range []string{"", "https://library.example.com", "https://library.example.com/", "http://192.168.1.20:8080"} {
		if err := Validate(def, v); err != nil {
			t.Errorf("Validate(%q) = %v, want it accepted", v, err)
		}
	}
	for _, v := range []string{
		"library.example.com",                   // no scheme
		"ftp://library.example.com",             // not the web
		"https://",                              // no host
		"https://library.example.com/register",  // a path: every link gets it twice
		"https://library.example.com/?x=1",      // a query
		"https://library.example.com/#top",      // a fragment
		"https://me:secret@library.example.com", // a password in every email
	} {
		if err := Validate(def, v); err == nil {
			t.Errorf("Validate(%q) accepted it", v)
		}
	}
}

// A key the registry does not hold is refused before the database is asked,
// so a misspelt key cannot store a value nothing will ever read. The Store
// here has no database: reaching it would panic.
func TestAnUnknownSettingIsRefusedBeforeItIsStored(t *testing.T) {
	s := &Store{}
	if err := s.Set(context.Background(), "auth.does_not_exist", "1", pgtype.UUID{}); !errors.Is(err, ErrUnknownKey) {
		t.Errorf("Set = %v, want ErrUnknownKey", err)
	}
	if err := s.Reset(context.Background(), "auth.does_not_exist"); !errors.Is(err, ErrUnknownKey) {
		t.Errorf("Reset = %v, want ErrUnknownKey", err)
	}
}

// The ceiling on what the server sends. On by default, because the
// burst it stops fills the home uplink for everyone else on the network; and
// zero is a real answer, for an operator whose line can take whatever comes.
func TestSendingIsHeldToFiveMegabitsUnlessSomebodyLiftsIt(t *testing.T) {
	item, ok := lookup(KeyServeMbps)
	if !ok {
		t.Fatalf("%s is not in the registry, so the ceiling cannot be changed", KeyServeMbps)
	}
	if item.Kind != KindFloat || item.Default != "5" {
		t.Fatalf("%s is %s defaulting to %q, want a float defaulting to 5", KeyServeMbps, item.Kind, item.Default)
	}
	if item.Min != "0" {
		t.Fatalf("the ceiling's minimum is %q; there is then no way to lift it", item.Min)
	}
}
