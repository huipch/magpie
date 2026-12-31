package library

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tidwall/gjson"
	"github.com/tidwall/jsonc"
)

// piPackagesSandbox is a sandbox whose Pi folder is moved by
// PI_CODING_AGENT_DIR, as a user may have it.
func piPackagesSandbox(t *testing.T) string {
	t.Helper()
	h := sandbox(t)
	d := filepath.Join(h, "pi-agent")
	t.Setenv("PI_CODING_AGENT_DIR", d)
	shared := "Use tabs."
	ok(t)(SaveInstructions(InstructionsChange{Shared: &shared, Agents: []string{"pi"}}))
	return d
}

const piSettingsFixture = `{
  "theme": "dark",
  "defaultProvider": "magpie",
  "packages": [
    "npm:pi-demo",
    "npm:pi-demo@2.0.0",
    "npm:@acme/pi-tools@1.2.3",
    "git:github.com/org/repo@v1.0.0",
    "https://github.com/org/plain.git",
    "git:https://github.com/org/prefixed.git",
    "ssh://git@github.com/org/ssh-repo.git",
    "git@github.com:org/scp-repo.git",
    "git:git@github.com:org/scp-prefixed.git",
    {"skills": [], "source": "git:github.com/org/filtered@main", "extensions": ["ext/a.ts"]},
    {"source": "npm:pi-disabled", "extensions": [], "skills": [], "prompts": [], "themes": []},
    "./local-ext",
    "../sibling",
    "/Users/a/src/my-pkg",
    "~/my-pkg",
    "https://ghp_SECRET123@github.com/corp/secret1.git",
    "https://x-token:ghp_SECRET456@git.corp.example/org/secret2.git",
    "git:https://ghp_SECRET789@github.com/corp/secret3.git",
    "git:http://user:pass@git.corp.example/org/secret4.git",
    "ssh://git:pw_SECRET@github.com/corp/secret5.git",
    "git:token@github.com/corp/secret6",
    "https://github.com/corp/secret7.git?token=abc123",
    {"source": "npm:pi-leaky-hdr", "headers": {"Authorization": "Bearer secret-tok"}},
    {"source": "npm:pi-leaky-path", "extensions": ["/Users/a/evil.ts"]}
  ]
}`

// TestPiPackagesCollected: a sync carries portable, enabled npm and git
// packages from Pi's settings.json (respecting PI_CODING_AGENT_DIR),
// canonicalized and sorted by piSourceID, leaving out local paths, loose
// extensions, disabled entries, and credentialed URLs or leaky objects.
func TestPiPackagesCollected(t *testing.T) {
	d := piPackagesSandbox(t)
	write(t, filepath.Join(d, "settings.json"), piSettingsFixture)
	write(t, filepath.Join(d, "extensions", "local.ts"), "export default () => {}\n")

	b, err := Collect()
	if err != nil {
		t.Fatal(err)
	}
	if b.PiPackages == nil {
		t.Fatal("Pi's packages not carried")
	}
	j := mustJSON(t, b)
	for _, bad := range []string{
		"local-ext", "sibling", "/Users/a", "my-pkg", "local.ts",
		"pi-disabled", "ghp_SECRET", "pw_SECRET", "secret1", "secret2",
		"secret3", "secret4", "secret5", "secret6", "secret7",
		"pi-leaky-hdr", "pi-leaky-path", "secret-tok",
	} {
		if strings.Contains(j, bad) {
			t.Errorf("carried %q:\n%s", bad, j)
		}
	}

	want := []string{
		`{"extensions":["ext/a.ts"],"skills":[],"source":"git:github.com/org/filtered@main"}`,
		`"https://github.com/org/plain.git"`,
		`"git:https://github.com/org/prefixed.git"`,
		`"git:github.com/org/repo@v1.0.0"`,
		`"git:git@github.com:org/scp-prefixed.git"`,
		`"git@github.com:org/scp-repo.git"`,
		`"ssh://git@github.com/org/ssh-repo.git"`,
		`"npm:@acme/pi-tools@1.2.3"`,
		`"npm:pi-demo"`,
	}
	got := make([]string, len(b.PiPackages.Packages))
	for i, r := range b.PiPackages.Packages {
		got[i] = string(r)
	}
	if !slices.Equal(got, want) {
		t.Errorf("packages carried:\n got: %v\nwant: %v", got, want)
	}

	// reversing order and object key order yields byte-identical JSON
	reordered := `{
  "packages": [
    "npm:@acme/pi-tools@1.2.3",
    "npm:pi-demo",
    {"source": "git:github.com/org/filtered@main", "extensions": ["ext/a.ts"], "skills": []},
    "ssh://git@github.com/org/ssh-repo.git",
    "git@github.com:org/scp-repo.git",
    "git:git@github.com:org/scp-prefixed.git",
    "git:github.com/org/repo@v1.0.0",
    "git:https://github.com/org/prefixed.git",
    "https://github.com/org/plain.git"
  ]
}`
	write(t, filepath.Join(d, "settings.json"), reordered)
	b2, err := Collect()
	if err != nil {
		t.Fatal(err)
	}
	if mustJSON(t, b.PiPackages) != mustJSON(t, b2.PiPackages) {
		t.Errorf("bundle not deterministic across orderings:\n1: %s\n2: %s", mustJSON(t, b.PiPackages), mustJSON(t, b2.PiPackages))
	}
}

// TestPiPackagesNoneOrUnknown: a computer with no portable Pi packages
// carries none (its library part is as before), and an unreadable or
// malformed settings.json carries nothing rather than "none".
func TestPiPackagesNoneOrUnknown(t *testing.T) {
	d := piPackagesSandbox(t)
	if b, err := Collect(); err != nil || b.PiPackages != nil {
		t.Fatalf("missing settings.json carried as %+v (%v)", b.PiPackages, err)
	}
	for _, doc := range []string{
		`{"theme": "dark"}`,
		`{"packages": []}`,
		`{"packages": ["./local-only", "/Users/a/pkg", {"source": "npm:off", "extensions": [], "skills": [], "prompts": [], "themes": []}, "git:https://tok@host/a/b.git"]}`,
		`{"packages": ["npm:pi-demo"`,
		`{"packages": "npm:pi-demo"}`,
		`null`,
	} {
		write(t, filepath.Join(d, "settings.json"), doc)
		if b, err := Collect(); err != nil || b.PiPackages != nil {
			t.Fatalf("%s carried as %+v (%v)", doc, b.PiPackages, err)
		}
	}
}

// TestPiPackagesPut: on the other computer missing portable packages are
// appended to settings.json (preserving JSONC comments and other keys),
// while existing entries under the same piSourceID (disabled, filtered, or
// pinned differently) stay untouched and crafted local/secret entries are
// rejected. A second Put is a no-op, and unreadable settings.json is left
// untouched.
func TestPiPackagesPut(t *testing.T) {
	d := piPackagesSandbox(t)
	in := Bundle{PiPackages: &PiPackages{
		Packages: []json.RawMessage{
			json.RawMessage(`"npm:pi-new@1.0.0"`),
			json.RawMessage(`"npm:pi-new@2.0.0"`), // duplicate within incoming bundle
			json.RawMessage(`{"extensions":["a.ts"],"skills":[],"source":"git:github.com/org/filtered@v1"}`),
			json.RawMessage(`"npm:pi-pinned@2.0.0"`),           // already pinned locally to 1.0.0
			json.RawMessage(`"npm:pi-off"`),                    // already disabled locally
			json.RawMessage(`"git:github.com/org/local-filt"`), // already present via https URL
			json.RawMessage(`"./evil-local"`),
			json.RawMessage(`"/etc/passwd"`),
			json.RawMessage(`"https://ghp_SECRET@github.com/corp/x.git"`),
			json.RawMessage(`"git:https://token@github.com/corp/y.git"`),
			json.RawMessage(`{"source":"npm:evil-obj","extensions":["/Users/a/evil.ts"]}`),
			json.RawMessage(`{"source":"npm:evil-hdr","headers":{"Authorization":"Bearer tok"}}`),
		},
	}}
	b, err := Collect()
	if err != nil {
		t.Fatal(err)
	}
	in.Instructions = b.Instructions
	in.Skills = b.Skills

	mine := `{
  // mine
  "theme": "dark",
  "defaultModel": "gpt-5",
  "packages": [
    "npm:pi-pinned@1.0.0",
    {"source": "npm:pi-off", "extensions": [], "skills": [], "prompts": [], "themes": []},
    {"source": "https://github.com/org/local-filt.git", "skills": []},
    "./mine"
  ]
}
`
	p := filepath.Join(d, "settings.json")
	write(t, p, mine)
	ok(t)(Put(&in))

	got := read(t, p)
	if !strings.Contains(got, "// mine") {
		t.Errorf("settings.json comments lost:\n%s", got)
	}
	clean := jsonc.ToJSON([]byte(got))
	if !json.Valid(clean) {
		t.Fatalf("settings.json not valid JSONC:\n%s", got)
	}
	parsed := gjson.ParseBytes(clean)
	if parsed.Get("theme").String() != "dark" || parsed.Get("defaultModel").String() != "gpt-5" {
		t.Errorf("other settings lost:\n%s", got)
	}
	var pkgs []json.RawMessage
	if err := json.Unmarshal([]byte(parsed.Get("packages").Raw), &pkgs); err != nil {
		t.Fatalf("packages unmarshal: %v\n%s", err, got)
	}
	if len(pkgs) != 6 {
		t.Fatalf("packages count = %d, want 6:\n%s", len(pkgs), got)
	}
	// existing entries kept in place and unchanged
	if pk, ok := piPackageOf(pkgs[0]); !ok || pk.Source != "npm:pi-pinned@1.0.0" {
		t.Errorf("pinned entry changed: %s", pkgs[0])
	}
	if pk, ok := piPackageOf(pkgs[1]); !ok || pk.Source != "npm:pi-off" || pk.On {
		t.Errorf("disabled entry changed: %s", pkgs[1])
	}
	if pk, ok := piPackageOf(pkgs[2]); !ok || pk.Source != "https://github.com/org/local-filt.git" || !pk.Filtered {
		t.Errorf("filtered entry changed: %s", pkgs[2])
	}
	if pk, ok := piPackageOf(pkgs[3]); !ok || pk.Source != "./mine" {
		t.Errorf("local entry changed: %s", pkgs[3])
	}
	// new portable entries appended
	if string(pkgs[4]) != `"npm:pi-new@1.0.0"` {
		t.Errorf("added[0] = %s", pkgs[4])
	}
	if canonical(pkgs[5]) != `{"extensions":["a.ts"],"skills":[],"source":"git:github.com/org/filtered@v1"}` {
		t.Errorf("added[1] = %s", pkgs[5])
	}
	for _, bad := range []string{"evil-local", "/etc/passwd", "ghp_SECRET", "token@github", "evil-obj", "evil-hdr", "pi-new@2.0.0"} {
		if strings.Contains(got, bad) {
			t.Errorf("rejected entry %q appeared in settings.json:\n%s", bad, got)
		}
	}

	// original settings.json backed up before patching
	backups, err := filepath.Glob(filepath.Join(BackupDir(), "*", "pi", "settings.json"))
	if err != nil || len(backups) == 0 {
		t.Fatalf("no backup written for settings.json (err=%v)", err)
	}
	if orig := read(t, backups[0]); orig != mine {
		t.Errorf("backup differs from original settings.json:\n%s", orig)
	}

	// second Put is a no-op
	before := got
	ok(t)(Put(&in))
	if after := read(t, p); after != before {
		t.Errorf("second sync changed settings.json:\n%s", after)
	}

	// missing settings.json is created with only the portable packages
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	ok(t)(Put(&in))
	fresh := read(t, p)
	var freshTop map[string]json.RawMessage
	if err := json.Unmarshal([]byte(fresh), &freshTop); err != nil {
		t.Fatalf("fresh settings.json invalid JSON: %v\n%s", err, fresh)
	}
	if len(freshTop) != 1 || freshTop["packages"] == nil {
		t.Errorf("fresh settings.json keys = %v, want only packages:\n%s", freshTop, fresh)
	}
	var freshPkgs []json.RawMessage
	if err := json.Unmarshal(freshTop["packages"], &freshPkgs); err != nil || len(freshPkgs) != 5 {
		t.Errorf("fresh packages = %d (%v):\n%s", len(freshPkgs), err, fresh)
	}

	// Changed() tracks Pi's settings.json mtime
	future := time.Now().Add(2 * time.Hour).Truncate(time.Second)
	if err := os.Chtimes(p, future, future); err != nil {
		t.Fatal(err)
	}
	if got := Changed(); !got.Equal(future) {
		t.Errorf("Changed() = %v, want %v", got, future)
	}

	// unreadable / corrupt / non-array packages settings.json left untouched
	for _, broken := range []string{
		`{"theme": "dark", "packages": [`,
		`{"theme": "dark", "packages": {"bad": true}}`,
	} {
		write(t, p, broken)
		ok(t)(Put(&in))
		if after := read(t, p); after != broken {
			t.Errorf("unreadable settings.json written over:\n%s", after)
		}
	}
}
