package deploy

import (
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/Fabled-Sword/librarian/internal/config"
)

// The templates are read from the package directory, which is where `go test`
// puts the working directory. No path search, no repo-root discovery.
var templates = []string{"docker-compose.yml", "fabledlibrarian.stack.yml"}

// Every key either template uses, modelled so the decoder below can be strict.
//
// Adding a genuinely new key means adding it here, and that friction is the
// point — the same trade the migrate job's EXPECTED_TABLES makes. Without it a
// misspelt `enviroment:` or `volums:` is silently ignored by Docker AND by this
// test, which is the pair of failures that lets a broken template ship.
//
// `restart:` and `healthcheck:` are left out on purpose, so a template that
// sets either fails to parse. The templates run on the orchestrator's
// defaults: the app waits for its database at startup, so it needs no restart
// policy or healthcheck to come up.
type service struct {
	Image       string         `yaml:"image"`
	DependsOn   any            `yaml:"depends_on"`
	Environment map[string]any `yaml:"environment"`
	Ports       []yaml.Node    `yaml:"ports"`
	Volumes     []yaml.Node    `yaml:"volumes"`
	Secrets     []string       `yaml:"secrets"`
	Networks    any            `yaml:"networks"`
	Deploy      any            `yaml:"deploy"`
}

type template struct {
	Version  string             `yaml:"version"`
	Services map[string]service `yaml:"services"`
	Volumes  map[string]any     `yaml:"volumes"`
	Secrets  map[string]any     `yaml:"secrets"`
	Networks map[string]any     `yaml:"networks"`
}

func load(t *testing.T, name string) template {
	t.Helper()
	b, err := os.ReadFile(name)
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	var tpl template
	dec := yaml.NewDecoder(strings.NewReader(string(b)))
	dec.KnownFields(true)
	if err := dec.Decode(&tpl); err != nil {
		t.Fatalf("parse %s: %v", name, err)
	}
	if len(tpl.Services) == 0 {
		t.Fatalf("%s declares no services", name)
	}
	return tpl
}

func TestTemplatesOnlySetVariablesTheProgramReads(t *testing.T) {
	known := config.Known()

	for _, name := range templates {
		tpl := load(t, name)
		found := 0
		for svc, s := range tpl.Services {
			for key := range s.Environment {
				if !strings.HasPrefix(key, config.Prefix) {
					continue // POSTGRES_* and friends are not ours to check.
				}
				found++
				// _FILE is the secret-file form lookup() also accepts, so
				// FL_DATABASE_URL_FILE names the same setting.
				bare := strings.TrimSuffix(strings.TrimPrefix(key, config.Prefix), "_FILE")
				if !slices.Contains(known, bare) {
					t.Errorf("%s: service %q sets %s, which config.Load does not read (known: %v)",
						name, svc, key, known)
				}
			}
		}
		// Without this the loop above passes on a file that sets nothing at
		// all — including one where every FL_ variable was renamed away.
		if found == 0 {
			t.Errorf("%s sets no %s variables; it cannot configure the app", name, config.Prefix)
		}
	}
}

func TestTemplatesAgreeOnTheImage(t *testing.T) {
	var seen string
	for _, name := range templates {
		got := load(t, name).Services["app"].Image
		if got == "" {
			t.Fatalf("%s: the app service has no image", name)
		}
		if seen == "" {
			seen = got
			continue
		}
		if got != seen {
			t.Errorf("templates disagree on the image: %q vs %q", seen, got)
		}
	}
}

// Root folder rows hold absolute paths and the scanner records what it walked,
// so a bind mounted at a different path inside the container makes every row
// point somewhere the host does not have. It reads as an empty library rather
// than as an error, which is why it is asserted rather than reviewed.
func TestBindMountsUseTheSamePathInsideAndOut(t *testing.T) {
	for _, name := range templates {
		for svc, s := range load(t, name).Services {
			for _, node := range s.Volumes {
				var src, dst string

				switch node.Kind {
				case yaml.ScalarNode: // "source:target[:opts]"
					parts := strings.Split(node.Value, ":")
					if len(parts) < 2 {
						t.Errorf("%s: service %q has an unparseable volume %q", name, svc, node.Value)
						continue
					}
					src, dst = parts[0], parts[1]
				case yaml.MappingNode: // long syntax
					var long struct {
						Type   string `yaml:"type"`
						Source string `yaml:"source"`
						Target string `yaml:"target"`
					}
					if err := node.Decode(&long); err != nil {
						t.Errorf("%s: service %q has an unparseable volume: %v", name, svc, err)
						continue
					}
					if long.Type != "bind" {
						continue
					}
					src, dst = long.Source, long.Target
				default:
					continue
				}

				// A source that is not an absolute path is a named volume,
				// which has no host path to agree with.
				if !strings.HasPrefix(src, "/") {
					continue
				}
				if src != dst {
					t.Errorf("%s: service %q binds %s to %s — they must be the same path", name, svc, src, dst)
				}
			}
		}
	}
}

var dsn = regexp.MustCompile(`^postgres://([^:@/]+):[^@]*@[^:/]+:\d+/([^?]+)`)

// The compose file spells the credentials twice: once creating the Postgres
// role and once in the DSN. They are far enough apart in the file to be edited
// singly, and the result is a container that starts and cannot authenticate.
func TestComposeDSNMatchesItsDatabase(t *testing.T) {
	tpl := load(t, "docker-compose.yml")

	url, _ := tpl.Services["app"].Environment[config.Prefix+"DATABASE_URL"].(string)
	m := dsn.FindStringSubmatch(url)
	if m == nil {
		t.Fatalf("could not read a postgres DSN out of %q", url)
	}

	db := tpl.Services["db"].Environment
	if user, _ := db["POSTGRES_USER"].(string); user != m[1] {
		t.Errorf("the DSN connects as %q but the database creates %q", m[1], user)
	}
	if name, _ := db["POSTGRES_DB"].(string); name != m[2] {
		t.Errorf("the DSN names database %q but the database creates %q", m[2], name)
	}
}
