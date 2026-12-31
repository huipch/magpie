package davsync

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tidwall/gjson"
	"github.com/tidwall/jsonc"

	"github.com/yetone/magpie/internal/agent"
	"github.com/yetone/magpie/internal/backup"
	"github.com/yetone/magpie/internal/library"
)

// A library that holds only Pi's packages is the user's, not an unset part
// a joining computer's library would be taken over by (#5642), adding a
// package changes the library's hash, and syncing between two computers
// delivers portable Pi packages additively while leaving local/secret ones
// and the receiving computer's own settings untouched.
func TestPiPackagesInLibraryPart(t *testing.T) {
	empty := func() backup.Bundle {
		return backup.Bundle{Library: &library.Bundle{MCP: []*library.Server{}, Skills: []*library.CarriedSkill{}}}
	}
	with := empty()
	with.Library.PiPackages = &library.PiPackages{Packages: []json.RawMessage{json.RawMessage(`"npm:pi-demo"`)}}
	if unset(with, "library") {
		t.Error("a library with Pi's packages said unset")
	}
	if hashes(with)["library"] == hashes(empty())["library"] {
		t.Error("Pi's packages didn't change the library's hash")
	}

	// End-to-end sync between two computers
	fake := &fakeDAV{files: map[string][]byte{}, etags: map[string]string{}, dirs: map[string]bool{"/dav": true}}
	srv := httptest.NewServer(fake)
	defer srv.Close()
	ctx := context.Background()
	cfg := Config{URL: srv.URL + "/dav/", User: "me", Password: "pw", Passphrase: "correct horse", Keys: true}
	now := func(t *testing.T) {
		t.Helper()
		if err := Now(ctx); err != nil {
			t.Fatal(err)
		}
		if v := Status(); v.Error != "" {
			t.Fatalf("sync: %+v", v)
		}
	}

	a, b := newComputer(t), newComputer(t)
	a.use(t)
	shared := "Use tabs."
	if _, err := library.SaveInstructions(library.InstructionsChange{Shared: &shared}); err != nil {
		t.Fatal(err)
	}
	aSettings := filepath.Join(string(a), ".pi", "agent", "settings.json")
	if err := os.MkdirAll(filepath.Dir(aSettings), 0o755); err != nil {
		t.Fatal(err)
	}
	aDoc := `{
  "theme": "dark",
  "packages": [
    "npm:pi-demo@1.0.0",
    {"source": "git:github.com/org/pi-kit@v1", "skills": []},
    "npm:pi-off-on-b",
    "./local-only",
    "git:https://ghp_SECRET@github.com/corp/private.git"
  ]
}`
	if err := os.WriteFile(aSettings, []byte(aDoc), 0o644); err != nil {
		t.Fatal(err)
	}
	Configure(cfg)
	now(t)

	b.use(t)
	bSettings := filepath.Join(string(b), ".pi", "agent", "settings.json")
	if err := os.MkdirAll(filepath.Dir(bSettings), 0o755); err != nil {
		t.Fatal(err)
	}
	bDoc := `{
  // b's settings
  "theme": "light",
  "packages": [
    {"source": "npm:pi-off-on-b", "extensions": [], "skills": [], "prompts": [], "themes": []}
  ]
}
`
	if err := os.WriteFile(bSettings, []byte(bDoc), 0o644); err != nil {
		t.Fatal(err)
	}
	Configure(cfg)
	now(t)

	gotBytes, err := os.ReadFile(bSettings)
	if err != nil {
		t.Fatal(err)
	}
	got := string(gotBytes)
	if !strings.Contains(got, "// b's settings") {
		t.Errorf("b's JSONC comment lost:\n%s", got)
	}
	parsed := gjson.ParseBytes(jsonc.ToJSON(gotBytes))
	if parsed.Get("theme").String() != "light" {
		t.Errorf("b's theme changed:\n%s", got)
	}
	var pkgs []json.RawMessage
	if err := json.Unmarshal([]byte(parsed.Get("packages").Raw), &pkgs); err != nil {
		t.Fatalf("b's packages unmarshal: %v\n%s", err, got)
	}
	if len(pkgs) != 3 {
		t.Fatalf("b's packages = %d, want 3:\n%s", len(pkgs), got)
	}
	if !strings.Contains(string(pkgs[0]), `"npm:pi-off-on-b"`) || !strings.Contains(string(pkgs[0]), `"extensions": []`) {
		t.Errorf("b's disabled package altered: %s", pkgs[0])
	}
	if !strings.Contains(got, `"npm:pi-demo@1.0.0"`) || !strings.Contains(got, `"git:github.com/org/pi-kit@v1"`) {
		t.Errorf("a's portable packages missing on b:\n%s", got)
	}
	for _, bad := range []string{"local-only", "ghp_SECRET", "corp/private"} {
		if strings.Contains(got, bad) {
			t.Errorf("non-portable %q synced to b:\n%s", bad, got)
		}
	}

	// A third computer with no Pi installed receives the synced packages
	// into a fresh settings.json without causing Pi to appear detected,
	// and a follow-up sync pushes nothing back.
	c := newComputer(t)
	c.use(t)
	Configure(cfg)
	now(t)
	cSettings := filepath.Join(string(c), ".pi", "agent", "settings.json")
	cBytes, err := os.ReadFile(cSettings)
	if err != nil {
		t.Fatalf("c's settings.json not created: %v", err)
	}
	if !strings.Contains(string(cBytes), `"npm:pi-demo@1.0.0"`) || !strings.Contains(string(cBytes), `"git:github.com/org/pi-kit@v1"`) {
		t.Errorf("c missing synced packages:\n%s", string(cBytes))
	}
	if slices.ContainsFunc(agent.Detected(), func(a *agent.Agent) bool { return a.ID == "pi" }) {
		t.Error("Pi falsely detected on a computer with only synced settings.json packages")
	}
	puts := fake.puts
	now(t)
	if fake.puts != puts {
		t.Errorf("c pushed back unchanged synced Pi packages (%d puts)", fake.puts-puts)
	}
}

// The sync's preview names each Pi package it would add or change.
func TestPiPackagesInPreview(t *testing.T) {
	at := func(pp *library.PiPackages) backup.Bundle {
		return backup.Bundle{Library: &library.Bundle{MCP: []*library.Server{}, Skills: []*library.CarriedSkill{}, PiPackages: pp}}
	}
	to := &library.PiPackages{
		Packages: []json.RawMessage{
			json.RawMessage(`{"skills":[],"source":"git:github.com/org/pi-kit@v1"}`),
			json.RawMessage(`"npm:pi-demo@1.0.0"`),
		},
	}
	got := diffItems(itemsOf(at(nil), "library"), itemsOf(at(to), "library"))
	want := []Item{
		{Kind: "piPackage", Name: "git:github.com/org/pi-kit@v1", Change: "added"},
		{Kind: "piPackage", Name: "npm:pi-demo@1.0.0", Change: "added"},
	}
	if !slices.Equal(got, want) {
		t.Errorf("preview: %+v, want %+v", got, want)
	}
	if got := diffItems(itemsOf(at(to), "library"), itemsOf(at(to), "library")); len(got) != 0 {
		t.Errorf("the same packages: %+v", got)
	}
	upgraded := &library.PiPackages{
		Packages: []json.RawMessage{
			json.RawMessage(`{"skills":[],"source":"git:github.com/org/pi-kit@v1"}`),
			json.RawMessage(`"npm:pi-demo@2.0.0"`),
		},
	}
	got = diffItems(itemsOf(at(to), "library"), itemsOf(at(upgraded), "library"))
	want = []Item{{Kind: "piPackage", Name: "npm:pi-demo@2.0.0", Change: "changed"}}
	if !slices.Equal(got, want) {
		t.Errorf("upgraded preview: %+v, want %+v", got, want)
	}
}
