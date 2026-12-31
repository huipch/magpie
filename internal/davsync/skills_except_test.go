package davsync

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/yetone/magpie/internal/backup"
	"github.com/yetone/magpie/internal/library"
)

func hasSkillOnDisk(c computer, name string) (inLib, inClaude bool) {
	_, libErr := os.Lstat(library.SkillPath(name))
	_, claudeErr := os.Lstat(filepath.Join(string(c), ".claude", "skills", name))
	return libErr == nil, claudeErr == nil
}

func skillText(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(library.SkillPath(name), "SKILL.md"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func skillGroupsHere(t *testing.T) []library.SkillGroup {
	t.Helper()
	v, err := library.Read(nil)
	if err != nil {
		t.Fatal(err)
	}
	return v.SkillGroups
}

// Per-device skill exclusion (Config.SkillsExcept): a personal computer
// excludes work skills (globs and exact names) while syncing generic skills.
// Excluded remote skills never land on disk or in agents; pushing edits to
// generic skills never deletes excluded skills or their SkillGroups on the
// server or work machines; local-only skills matching SkillsExcept survive
// incoming syncs and are never uploaded; removing a previously-synced work
// skill locally after enabling SkillsExcept neither deletes it on the server
// nor re-downloads it.
func TestSyncSkillsExcept(t *testing.T) {
	fake, cfg := scopeServer(t)

	// Work machine A uploads generic + work skills and their skill groups.
	a := newComputer(t)
	a.use(t)
	os.MkdirAll(filepath.Join(string(a), ".claude"), 0o755)
	for _, s := range []struct{ name, body string }{
		{"generic", "Generic skill v1."},
		{"wstack-sql", "Work SQL skill v1."},
		{"wstack-diagram", "Work diagram skill v1."},
		{"a1", "Internal a1 CLI skill v1."},
	} {
		if _, err := library.CreateSkill(s.name, s.body, []string{"claude"}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := library.GroupSkills("", "work", []string{"wstack-sql", "a1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := library.GroupSkills("", "tools", []string{"generic", "wstack-diagram"}); err != nil {
		t.Fatal(err)
	}
	if err := Configure(cfg); err != nil {
		t.Fatal(err)
	}
	syncOK(t)
	if got := envelopeVersion(t, fake); got != 1 {
		t.Fatalf("envelope version = %d, want 1", got)
	}

	// Personal machine B configures SkillsExcept with duplicates and whitespace.
	b := newComputer(t)
	b.use(t)
	os.MkdirAll(filepath.Join(string(b), ".claude"), 0o755)
	cfgB := cfg
	cfgB.SkillsExcept = []string{" wstack-* ", "a1", "wstack-*", ""}
	if err := Configure(cfgB); err != nil {
		t.Fatal(err)
	}
	v := syncOK(t)
	if !slices.Equal(v.SkillsExcept, []string{"a1", "wstack-*"}) {
		t.Fatalf("Status().SkillsExcept = %v, want [a1 wstack-*]", v.SkillsExcept)
	}
	if got := skillNames(t); !slices.Equal(got, []string{"generic"}) {
		t.Fatalf("b's skills after join = %v, want [generic]", got)
	}
	if inLib, inClaude := hasSkillOnDisk(b, "generic"); !inLib || !inClaude {
		t.Fatalf("generic on b: inLib=%v inClaude=%v", inLib, inClaude)
	}
	for _, excluded := range []string{"wstack-sql", "wstack-diagram", "a1"} {
		if inLib, inClaude := hasSkillOnDisk(b, excluded); inLib || inClaude {
			t.Fatalf("excluded skill %s landed on b: inLib=%v inClaude=%v", excluded, inLib, inClaude)
		}
	}
	if got := skillGroupsHere(t); !reflect.DeepEqual(got, []library.SkillGroup{{Name: "tools", Skills: []string{"generic"}}}) {
		t.Fatalf("b's skill groups = %+v", got)
	}

	// B adds a local-only excluded skill, adds a generic skill, and edits generic.
	if _, err := library.CreateSkill("wstack-local", "Personal local-only skill.", []string{"claude"}); err != nil {
		t.Fatal(err)
	}
	if _, err := library.CreateSkill("personal", "Personal shared skill.", []string{"claude"}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(library.SkillPath("generic"), "SKILL.md"),
		[]byte("---\nname: generic\ndescription: Generic skill v2.\n---\nGeneric skill v2.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	syncOK(t)
	if got := envelopeVersion(t, fake); got != 1 {
		t.Fatalf("envelope version after b's push = %d, want 1", got)
	}

	// Server must still have all work skills and their SkillGroups, and must NOT have wstack-local.
	srv := serverBundle(t, fake)
	wantServerSkills := []string{"a1", "generic", "personal", "wstack-diagram", "wstack-sql"}
	if got := bundleSkills(srv.Library); !slices.Equal(got, wantServerSkills) {
		t.Fatalf("server skills after b's push = %v, want %v", got, wantServerSkills)
	}
	wantServerGroups := []library.SkillGroup{
		{Name: "work", Skills: []string{"wstack-sql", "a1"}},
		{Name: "tools", Skills: []string{"generic", "wstack-diagram"}},
	}
	if srv.Library.SkillGroups == nil || !reflect.DeepEqual(*srv.Library.SkillGroups, wantServerGroups) {
		t.Fatalf("server skill groups after b's push = %+v, want %+v", srv.Library.SkillGroups, wantServerGroups)
	}

	// Work machine A syncs: receives generic v2 + personal, keeps all work skills and groups intact.
	a.use(t)
	syncOK(t)
	if got := skillNames(t); !slices.Equal(got, wantServerSkills) {
		t.Fatalf("a's skills after b's push = %v, want %v", got, wantServerSkills)
	}
	if !strings.Contains(skillText(t, "generic"), "Generic skill v2.") {
		t.Fatalf("a didn't receive generic v2: %q", skillText(t, "generic"))
	}
	if got := skillGroupsHere(t); !reflect.DeepEqual(got, wantServerGroups) {
		t.Fatalf("a's skill groups after b's push = %+v, want %+v", got, wantServerGroups)
	}

	// A modifies an excluded skill (wstack-sql) and syncs.
	if err := os.WriteFile(filepath.Join(library.SkillPath("wstack-sql"), "SKILL.md"),
		[]byte("---\nname: wstack-sql\ndescription: Work SQL skill v2.\n---\nWork SQL skill v2.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	syncOK(t)

	// B syncs: does not push, does not download wstack-sql, keeps wstack-local untouched.
	b.use(t)
	puts := fake.puts
	syncOK(t)
	if fake.puts != puts {
		t.Fatalf("b pushed (%d puts) after a edited only an excluded skill", fake.puts-puts)
	}
	if inLib, inClaude := hasSkillOnDisk(b, "wstack-sql"); inLib || inClaude {
		t.Fatalf("wstack-sql landed on b after a edited it: inLib=%v inClaude=%v", inLib, inClaude)
	}
	if inLib, inClaude := hasSkillOnDisk(b, "wstack-local"); !inLib || !inClaude {
		t.Fatalf("local excluded skill wstack-local lost on b: inLib=%v inClaude=%v", inLib, inClaude)
	}
	if !strings.Contains(skillText(t, "wstack-local"), "Personal local-only skill.") {
		t.Fatalf("wstack-local content changed: %q", skillText(t, "wstack-local"))
	}

	// Computer C joined BEFORE enabling SkillsExcept, then enables SkillsExcept
	// and removes previously-synced work skills locally.
	c := newComputer(t)
	c.use(t)
	os.MkdirAll(filepath.Join(string(c), ".claude"), 0o755)
	if err := Configure(cfg); err != nil {
		t.Fatal(err)
	}
	syncOK(t)
	if got := skillNames(t); !slices.Equal(got, wantServerSkills) {
		t.Fatalf("c's skills before excluding = %v", got)
	}
	cfgC := cfg
	cfgC.SkillsExcept = []string{"wstack-*", "a1"}
	if err := Configure(cfgC); err != nil {
		t.Fatal(err)
	}
	puts = fake.puts
	syncOK(t)
	if fake.puts != puts {
		t.Fatalf("enabling SkillsExcept on c wrote to server (%d puts)", fake.puts-puts)
	}
	for _, rm := range []string{"a1", "wstack-sql", "wstack-diagram"} {
		if _, err := library.RemoveSkill(rm); err != nil {
			t.Fatal(err)
		}
	}
	puts = fake.puts
	syncOK(t)
	if fake.puts != puts {
		t.Fatalf("removing excluded skills locally on c pushed to server (%d puts)", fake.puts-puts)
	}
	if got := skillNames(t); !slices.Equal(got, []string{"generic", "personal"}) {
		t.Fatalf("c re-downloaded removed excluded skills: %v", got)
	}
	// Even after A updates generic and wstack-sql, C gets generic and still does not re-download work skills.
	a.use(t)
	if err := os.WriteFile(filepath.Join(library.SkillPath("generic"), "SKILL.md"),
		[]byte("---\nname: generic\ndescription: Generic skill v3.\n---\nGeneric skill v3.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	syncOK(t)
	c.use(t)
	syncOK(t)
	if got := skillNames(t); !slices.Equal(got, []string{"generic", "personal"}) {
		t.Fatalf("c re-downloaded excluded skills after a updated generic: %v", got)
	}
	if !strings.Contains(skillText(t, "generic"), "Generic skill v3.") {
		t.Fatalf("c didn't get generic v3: %q", skillText(t, "generic"))
	}
	// Server still has every work skill intact.
	if got := bundleSkills(serverBundle(t, fake).Library); !slices.Equal(got, wantServerSkills) {
		t.Fatalf("server lost work skills after c removed them locally: %v", got)
	}
}

// Removing a pattern from SkillsExcept pulls newly un-excluded skills in
// cleanly without clobbering local skills (local wins on a shared name), and
// a first writer with SkillsExcept does not upload its excluded skills.
func TestSyncSkillsExceptUnexclude(t *testing.T) {
	// First writer with SkillsExcept must not upload local excluded skills.
	fakeFirst, cfgFirst := scopeServer(t)
	firstComp := newComputer(t)
	firstComp.use(t)
	os.MkdirAll(filepath.Join(string(firstComp), ".claude"), 0o755)
	if _, err := library.CreateSkill("generic", "Generic.", []string{"claude"}); err != nil {
		t.Fatal(err)
	}
	if _, err := library.CreateSkill("wstack-secret", "Local only.", []string{"claude"}); err != nil {
		t.Fatal(err)
	}
	cfgFirst.SkillsExcept = []string{"wstack-*"}
	if err := Configure(cfgFirst); err != nil {
		t.Fatal(err)
	}
	syncOK(t)
	if got := bundleSkills(serverBundle(t, fakeFirst).Library); !slices.Equal(got, []string{"generic"}) {
		t.Fatalf("first writer uploaded excluded skill: %v", got)
	}
	if got := envelopeVersion(t, fakeFirst); got != 1 {
		t.Fatalf("first writer envelope version = %d, want 1", got)
	}

	// Now test un-excluding patterns between work machine A and personal machine B.
	fake, cfg := scopeServer(t)
	a := newComputer(t)
	a.use(t)
	os.MkdirAll(filepath.Join(string(a), ".claude"), 0o755)
	for _, s := range []struct{ name, body string }{
		{"generic", "Generic A."},
		{"a1", "Work a1."},
		{"wstack-sql", "Work SQL A."},
	} {
		if _, err := library.CreateSkill(s.name, s.body, []string{"claude"}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := library.GroupSkills("", "work", []string{"a1", "wstack-sql"}); err != nil {
		t.Fatal(err)
	}
	if err := Configure(cfg); err != nil {
		t.Fatal(err)
	}
	syncOK(t)

	b := newComputer(t)
	b.use(t)
	os.MkdirAll(filepath.Join(string(b), ".claude"), 0o755)
	cfgB := cfg
	cfgB.SkillsExcept = []string{"a1", "wstack-*"}
	if err := Configure(cfgB); err != nil {
		t.Fatal(err)
	}
	syncOK(t)
	// B has a local non-excluded skill and a local excluded skill matching wstack-sql.
	if _, err := library.CreateSkill("personal", "Personal B.", []string{"claude"}); err != nil {
		t.Fatal(err)
	}
	if _, err := library.CreateSkill("wstack-sql", "Personal local wstack-sql.", []string{"claude"}); err != nil {
		t.Fatal(err)
	}
	syncOK(t)

	// Remove "a1" from SkillsExcept (keeping "wstack-*"): Preview shows a1 added,
	// omits wstack-sql; sync brings a1 in with its group without clobbering personal
	// or wstack-sql, and server still has wstack-sql from A!
	cfgB.SkillsExcept = []string{"wstack-*"}
	if err := Configure(cfgB); err != nil {
		t.Fatal(err)
	}
	plan, err := Preview(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	sawA1 := false
	for _, pp := range plan.Parts {
		for _, it := range pp.Items {
			if it.Name == "wstack-sql" {
				t.Fatalf("preview mentioned still-excluded wstack-sql: %+v", it)
			}
			if it.Name == "a1" && it.Change == "added" {
				sawA1 = true
			}
		}
	}
	if !sawA1 {
		t.Fatalf("preview did not list newly un-excluded a1 as added: %+v", plan.Parts)
	}
	syncOK(t)
	if got := skillNames(t); !slices.Equal(got, []string{"a1", "generic", "personal", "wstack-sql"}) {
		t.Fatalf("b's skills after un-excluding a1 = %v", got)
	}
	if !strings.Contains(skillText(t, "a1"), "Work a1.") {
		t.Fatalf("b didn't get a1: %q", skillText(t, "a1"))
	}
	if !strings.Contains(skillText(t, "wstack-sql"), "Personal local wstack-sql.") {
		t.Fatalf("b's local wstack-sql was clobbered: %q", skillText(t, "wstack-sql"))
	}
	if !strings.Contains(skillText(t, "personal"), "Personal B.") {
		t.Fatalf("b's personal skill was clobbered: %q", skillText(t, "personal"))
	}
	// Server's wstack-sql must still be A's version (not overwritten by B's excluded copy).
	srv := serverBundle(t, fake)
	for _, s := range srv.Library.Skills {
		if s.Name == "wstack-sql" && !strings.Contains(string(s.Files["SKILL.md"]), "Work SQL A.") {
			t.Fatalf("server's wstack-sql was overwritten: %q", s.Files["SKILL.md"])
		}
	}

	// Now clear SkillsExcept completely: B's local wstack-sql wins on collision
	// (not clobbered!) and goes up to the server.
	cfgB.SkillsExcept = nil
	if err := Configure(cfgB); err != nil {
		t.Fatal(err)
	}
	syncOK(t)
	if !strings.Contains(skillText(t, "wstack-sql"), "Personal local wstack-sql.") {
		t.Fatalf("clearing SkillsExcept clobbered b's local wstack-sql: %q", skillText(t, "wstack-sql"))
	}
	a.use(t)
	syncOK(t)
	if !strings.Contains(skillText(t, "wstack-sql"), "Personal local wstack-sql.") {
		t.Fatalf("b's un-excluded wstack-sql did not propagate to a: %q", skillText(t, "wstack-sql"))
	}

	// FollowServer=true removing a pattern pulls the newly un-excluded skill
	// from the server without pushing anything up.
	f := newComputer(t)
	f.use(t)
	os.MkdirAll(filepath.Join(string(f), ".claude"), 0o755)
	cfgF := cfg
	cfgF.SkillsExcept = []string{"a1", "wstack-*"}
	if err := Configure(cfgF); err != nil {
		t.Fatal(err)
	}
	if err := SetFollowServer(true); err != nil {
		t.Fatal(err)
	}
	syncOK(t)
	if got := skillNames(t); !slices.Equal(got, []string{"generic", "personal"}) {
		t.Fatalf("follower skills before un-excluding = %v", got)
	}
	cfgF.SkillsExcept = []string{"wstack-*"}
	if err := Configure(cfgF); err != nil {
		t.Fatal(err)
	}
	puts := fake.puts
	syncOK(t)
	if fake.puts != puts {
		t.Fatalf("follower pushed %d times on un-exclude", fake.puts-puts)
	}
	if got := skillNames(t); !slices.Equal(got, []string{"a1", "generic", "personal"}) {
		t.Fatalf("follower skills after un-excluding a1 = %v", got)
	}

	// Turning skills=no back to skills=yes while SkillsExcept is set still
	// excludes matching skills both ways and preserves remote's excluded skills.
	g := newComputer(t)
	g.use(t)
	os.MkdirAll(filepath.Join(string(g), ".claude"), 0o755)
	no := false
	cfgG := cfg
	cfgG.Skills = &no
	cfgG.SkillsExcept = []string{"wstack-*"}
	if err := Configure(cfgG); err != nil {
		t.Fatal(err)
	}
	syncOK(t)
	if _, err := library.CreateSkill("wstack-only-g", "Only on G.", []string{"claude"}); err != nil {
		t.Fatal(err)
	}
	if _, err := library.CreateSkill("shared-g", "Shared from G.", []string{"claude"}); err != nil {
		t.Fatal(err)
	}
	cfgG.Skills = nil
	if err := Configure(cfgG); err != nil {
		t.Fatal(err)
	}
	syncOK(t)
	if got := skillNames(t); !slices.Equal(got, []string{"a1", "generic", "personal", "shared-g", "wstack-only-g"}) {
		t.Fatalf("g's skills after skills=yes with SkillsExcept = %v", got)
	}
	if got := bundleSkills(serverBundle(t, fake).Library); !slices.Equal(got, []string{"a1", "generic", "personal", "shared-g", "wstack-sql"}) {
		t.Fatalf("server skills after g turned skills on with SkillsExcept = %v", got)
	}
}

// Preview omits excluded skills, Restore respects SkillsExcept (not landing
// excluded skills and preserving local excluded ones), SetupText omits
// SkillsExcept, and malformed globs are rejected.
func TestSyncSkillsExceptPreviewRestoreAndSetupText(t *testing.T) {
	fake, cfg := scopeServer(t)

	// Invalid glob rejected early by Check and Configure.
	bad := cfg
	bad.SkillsExcept = []string{"wstack-*", "[bad"}
	if err := Check(bad); err == nil {
		t.Fatal("Check accepted invalid glob pattern")
	}
	if err := Configure(bad); err == nil {
		t.Fatal("Configure accepted invalid glob pattern")
	}

	// Old sync.json without skillsExcept unmarshals cleanly with nil.
	var old Config
	if err := json.Unmarshal([]byte(`{"url":"https://dav.example.com/dav/","passphrase":"p"}`), &old); err != nil || old.SkillsExcept != nil {
		t.Fatalf("old config unmarshal: %+v %v", old, err)
	}

	// Setup work machine A with generic + wstack-sql.
	a := newComputer(t)
	a.use(t)
	os.MkdirAll(filepath.Join(string(a), ".claude"), 0o755)
	if _, err := library.CreateSkill("generic", "Generic v1.", []string{"claude"}); err != nil {
		t.Fatal(err)
	}
	if _, err := library.CreateSkill("wstack-sql", "Work SQL.", []string{"claude"}); err != nil {
		t.Fatal(err)
	}
	if err := Configure(cfg); err != nil {
		t.Fatal(err)
	}
	syncOK(t)

	// Personal machine B has SkillsExcept: ["wstack-*"].
	b := newComputer(t)
	b.use(t)
	os.MkdirAll(filepath.Join(string(b), ".claude"), 0o755)
	cfgB := cfg
	cfgB.SkillsExcept = []string{"wstack-*"}
	if err := Configure(cfgB); err != nil {
		t.Fatal(err)
	}

	// SetupText must omit SkillsExcept completely.
	text, err := SetupText()
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(text, SetupPrefix))
	if err != nil {
		t.Fatal(err)
	}
	plain, err := backup.OpenData(sealed, cfg.Passphrase)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(plain), "skillsExcept") || strings.Contains(string(plain), "wstack-") {
		t.Fatalf("SetupText carried SkillsExcept: %s", plain)
	}

	// Preview before first sync omits wstack-sql.
	plan, err := Preview(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	sawGeneric := false
	for _, pp := range plan.Parts {
		for _, it := range pp.Items {
			if it.Name == "wstack-sql" {
				t.Fatalf("preview included excluded skill: %+v", it)
			}
			if it.Name == "generic" {
				sawGeneric = true
			}
		}
	}
	if !sawGeneric {
		t.Fatalf("preview did not include generic skill: %+v", plan.Parts)
	}

	syncOK(t)
	// Add local excluded skill and corrupt generic locally; Restore must
	// restore generic, NOT land wstack-sql, and keep wstack-local intact.
	if _, err := library.CreateSkill("wstack-local", "Keep me on restore.", []string{"claude"}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(library.SkillPath("generic"), "SKILL.md"),
		[]byte("---\nname: generic\ndescription: Broken local.\n---\nBroken local.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	brought, err := Restore(context.Background())
	if err != nil || !slices.Contains(brought, "library") {
		t.Fatalf("Restore = %v, %v", brought, err)
	}
	if !strings.Contains(skillText(t, "generic"), "Generic v1.") {
		t.Fatalf("Restore didn't restore generic: %q", skillText(t, "generic"))
	}
	if inLib, inClaude := hasSkillOnDisk(b, "wstack-sql"); inLib || inClaude {
		t.Fatalf("Restore landed excluded skill wstack-sql: inLib=%v inClaude=%v", inLib, inClaude)
	}
	if inLib, inClaude := hasSkillOnDisk(b, "wstack-local"); !inLib || !inClaude {
		t.Fatalf("Restore deleted local excluded skill wstack-local: inLib=%v inClaude=%v", inLib, inClaude)
	}
	if !strings.Contains(skillText(t, "wstack-local"), "Keep me on restore.") {
		t.Fatalf("Restore altered local excluded skill: %q", skillText(t, "wstack-local"))
	}

	// UndoSync after bringing a remote generic update: editing local excluded
	// wstack-local must not trigger ChangedSince, and UndoSync keeps wstack-local.
	a.use(t)
	if err := os.WriteFile(filepath.Join(library.SkillPath("generic"), "SKILL.md"),
		[]byte("---\nname: generic\ndescription: Generic v2.\n---\nGeneric v2.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	syncOK(t)
	b.use(t)
	syncOK(t)
	if !strings.Contains(skillText(t, "generic"), "Generic v2.") {
		t.Fatalf("b didn't get generic v2: %q", skillText(t, "generic"))
	}
	if err := os.WriteFile(filepath.Join(library.SkillPath("wstack-local"), "SKILL.md"),
		[]byte("---\nname: wstack-local\ndescription: Edited local excluded.\n---\nEdited local excluded.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	undone, err := UndoSync(false)
	if err != nil || !slices.Contains(undone, "library") {
		t.Fatalf("UndoSync after editing excluded skill = %v, %v", undone, err)
	}
	if !strings.Contains(skillText(t, "generic"), "Generic v1.") {
		t.Fatalf("UndoSync didn't revert generic: %q", skillText(t, "generic"))
	}
	if !strings.Contains(skillText(t, "wstack-local"), "Edited local excluded.") {
		t.Fatalf("UndoSync clobbered local excluded skill: %q", skillText(t, "wstack-local"))
	}

	// Upload over an empty/corrupted server file strips b's local excluded
	// wstack-local and restores the server's cached wstack-sql.
	fake.mu.Lock()
	fake.files[serverFile] = []byte{}
	fake.etags[serverFile] = `"empty"`
	fake.mu.Unlock()
	if err := Upload(context.Background()); err != nil {
		t.Fatalf("Upload: %v", err)
	}
	if got := bundleSkills(serverBundle(t, fake).Library); !slices.Equal(got, []string{"generic", "wstack-sql"}) {
		t.Fatalf("server skills after Upload = %v, want [generic wstack-sql]", got)
	}
}
