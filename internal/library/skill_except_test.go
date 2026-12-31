package library

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestCleanAndMatchSkillPatterns(t *testing.T) {
	got, err := CleanSkillPatterns([]string{" wstack-* ", "", "a1", "wstack-*", "qoder-?", "   "})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"a1", "qoder-?", "wstack-*"}
	if !slices.Equal(got, want) {
		t.Fatalf("CleanSkillPatterns = %v, want %v", got, want)
	}
	if empty, err := CleanSkillPatterns([]string{"", "  "}); err != nil || empty != nil {
		t.Fatalf("empty CleanSkillPatterns = %v, %v", empty, err)
	}
	for _, bad := range []string{"[bad", "wstack-[", `trail\`, "[]"} {
		if _, err := CleanSkillPatterns([]string{"ok-*", bad}); err == nil {
			t.Errorf("CleanSkillPatterns(%q): expected error, got nil", bad)
		}
	}
	for _, tc := range []struct {
		name string
		want bool
	}{
		{"a1", true},
		{"A1", false},
		{"a10", false},
		{"wstack-sql", true},
		{"wstack-", true},
		{"qoder-1", true},
		{"qoder-12", false},
		{"generic", false},
	} {
		if got := MatchesSkillPattern(tc.name, want); got != tc.want {
			t.Errorf("MatchesSkillPattern(%q) = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestBundleExceptAndWithSkillsOf(t *testing.T) {
	groups := []SkillGroup{
		{Name: "work", Skills: []string{"wstack-sql", "a1"}},
		{Name: "tools", Skills: []string{"generic", "wstack-diagram", "pdf"}},
		{Name: "misc", Skills: []string{"git"}},
	}
	remote := &Bundle{
		Skills: []*CarriedSkill{
			{Name: "a1"},
			{Name: "generic"},
			{Name: "git"},
			{Name: "pdf"},
			{Name: "wstack-diagram"},
			{Name: "wstack-sql"},
		},
		SkillGroups: &groups,
	}
	pats := []string{"a1", "wstack-*"}

	stripped := remote.ExceptSkills(pats)
	var names []string
	for _, s := range stripped.Skills {
		names = append(names, s.Name)
	}
	if !slices.Equal(names, []string{"generic", "git", "pdf"}) {
		t.Fatalf("ExceptSkills skills = %v", names)
	}
	wantStrippedGroups := []SkillGroup{
		{Name: "tools", Skills: []string{"generic", "pdf"}},
		{Name: "misc", Skills: []string{"git"}},
	}
	if stripped.SkillGroups == nil || !reflect.DeepEqual(*stripped.SkillGroups, wantStrippedGroups) {
		t.Fatalf("ExceptSkills groups = %+v, want %+v", stripped.SkillGroups, wantStrippedGroups)
	}
	// original untouched
	if len(remote.Skills) != 6 || len(*remote.SkillGroups) != 3 {
		t.Fatalf("ExceptSkills mutated source bundle")
	}

	// local adds a generic skill and a local-only excluded skill; WithSkillsOf
	// strips local excluded skills and restores remote's excluded skills and
	// SkillGroups in their original positions
	localGroups := []SkillGroup{
		{Name: "tools", Skills: []string{"generic", "pdf"}},
		{Name: "misc", Skills: []string{"git", "personal"}},
		{Name: "local-only", Skills: []string{"wstack-local"}},
	}
	local := &Bundle{
		Skills: []*CarriedSkill{
			{Name: "generic"},
			{Name: "git"},
			{Name: "pdf"},
			{Name: "personal"},
			{Name: "wstack-local"},
		},
		SkillGroups: &localGroups,
	}
	merged := local.WithSkillsOf(remote, pats)
	var mergedNames []string
	for _, s := range merged.Skills {
		mergedNames = append(mergedNames, s.Name)
	}
	if !slices.Equal(mergedNames, []string{"a1", "generic", "git", "pdf", "personal", "wstack-diagram", "wstack-sql"}) {
		t.Fatalf("WithSkillsOf skills = %v", mergedNames)
	}
	wantMergedGroups := []SkillGroup{
		{Name: "work", Skills: []string{"wstack-sql", "a1"}},
		{Name: "tools", Skills: []string{"generic", "wstack-diagram", "pdf"}},
		{Name: "misc", Skills: []string{"git", "personal"}},
	}
	if merged.SkillGroups == nil || !reflect.DeepEqual(*merged.SkillGroups, wantMergedGroups) {
		t.Fatalf("WithSkillsOf groups = %+v, want %+v", merged.SkillGroups, wantMergedGroups)
	}

	// all skills excluded keeps non-nil empty slice matching Collect
	onlyWork := &Bundle{Skills: []*CarriedSkill{{Name: "wstack-sql"}}, SkillGroups: &[]SkillGroup{{Name: "work", Skills: []string{"wstack-sql"}}}}
	empty := onlyWork.ExceptSkills(pats)
	if empty.Skills == nil || len(empty.Skills) != 0 {
		t.Fatalf("all-excluded Skills = %#v, want non-nil empty slice", empty.Skills)
	}
	if empty.SkillGroups == nil || len(*empty.SkillGroups) != 0 {
		t.Fatalf("all-excluded SkillGroups = %#v, want non-nil empty slice", empty.SkillGroups)
	}
}

func TestMergeUnexcludedSkills(t *testing.T) {
	localGroups := []SkillGroup{{Name: "mine", Skills: []string{"a1"}}}
	remoteGroups := []SkillGroup{{Name: "work", Skills: []string{"a1", "qoder-x", "wstack-sql"}}}
	local := &Bundle{
		Skills: []*CarriedSkill{
			{Name: "a1", Note: "local-a1"},
			{Name: "generic", Note: "local-generic"},
		},
		SkillGroups: &localGroups,
	}
	remote := &Bundle{
		Skills: []*CarriedSkill{
			{Name: "a1", Note: "remote-a1"},
			{Name: "generic", Note: "remote-generic"},
			{Name: "qoder-x", Note: "remote-qoder"},
			{Name: "wstack-sql", Note: "remote-wstack"},
		},
		SkillGroups: &remoteGroups,
	}
	was := []string{"a1", "qoder-*", "wstack-*"}
	now := []string{"wstack-*"}

	got := MergeUnexcludedSkills(local, local, remote, was, now)
	byName := map[string]string{}
	for _, s := range got.Skills {
		byName[s.Name] = s.Note
	}
	if byName["a1"] != "local-a1" || byName["qoder-x"] != "remote-qoder" || byName["generic"] != "local-generic" || byName["wstack-sql"] != "" {
		t.Fatalf("MergeUnexcludedSkills skills = %+v", byName)
	}
	wantGroups := []SkillGroup{
		{Name: "work", Skills: []string{"qoder-x"}},
		{Name: "mine", Skills: []string{"a1"}},
	}
	if got.SkillGroups == nil || !reflect.DeepEqual(*got.SkillGroups, wantGroups) {
		t.Fatalf("MergeUnexcludedSkills groups = %+v, want %+v", got.SkillGroups, wantGroups)
	}
}

func TestPutExceptSkipsExcludedAndPreservesLocal(t *testing.T) {
	h := sandbox(t)
	// local has a local-only skill matching wstack-* in a local group, and an
	// old synced skill that should be replaced by incoming generic
	skill(t, filepath.Join(h, "local-src/wstack-local"), "wstack-local", "Local work tool")
	skill(t, filepath.Join(h, "local-src/old-generic"), "old-generic", "Old generic")
	ok(t)(InstallSkills(filepath.Join(h, "local-src"), []string{"wstack-local", "old-generic"}, []string{"claude"}))
	ok(t)(GroupSkills("", "my-local", []string{"wstack-local"}))

	remoteGroups := []SkillGroup{
		{Name: "work", Skills: []string{"wstack-sql", "a1"}},
		{Name: "shared", Skills: []string{"generic", "a1"}},
	}
	incoming := &Bundle{
		MCP: []*Server{},
		Skills: []*CarriedSkill{
			{Name: "a1", Agents: []string{"claude"}, Files: map[string][]byte{"SKILL.md": []byte("---\nname: a1\ndescription: A1\n---\n")}},
			{Name: "generic", Agents: []string{"claude"}, Files: map[string][]byte{"SKILL.md": []byte("---\nname: generic\ndescription: Generic\n---\n")}},
			{Name: "wstack-sql", Agents: []string{"claude"}, Files: map[string][]byte{"SKILL.md": []byte("---\nname: wstack-sql\ndescription: SQL\n---\n")}},
		},
		SkillGroups: &remoteGroups,
	}

	// invalid pattern fails closed without touching disk
	if _, err := PutExcept(incoming, []string{"[bad"}); err == nil {
		t.Fatal("PutExcept accepted invalid glob pattern")
	}

	ok(t)(PutExcept(incoming, []string{"wstack-*", "a1"}))

	// generic landed in library and claude; old-generic removed; excluded skills
	// never landed; local wstack-local survived in library, agent, and its group
	for _, mustExist := range []string{
		filepath.Join(SkillPath("generic"), "SKILL.md"),
		filepath.Join(h, ".claude/skills/generic/SKILL.md"),
		filepath.Join(SkillPath("wstack-local"), "SKILL.md"),
		filepath.Join(h, ".claude/skills/wstack-local/SKILL.md"),
	} {
		if _, err := os.Stat(mustExist); err != nil {
			t.Errorf("expected %s to exist: %v", mustExist, err)
		}
	}
	for _, mustAbsent := range []string{
		SkillPath("wstack-sql"),
		filepath.Join(h, ".claude/skills/wstack-sql"),
		SkillPath("a1"),
		filepath.Join(h, ".claude/skills/a1"),
		SkillPath("old-generic"),
	} {
		if _, err := os.Lstat(mustAbsent); err == nil {
			t.Errorf("expected %s to be absent", mustAbsent)
		}
	}
	v, err := Read(nil)
	if err != nil {
		t.Fatal(err)
	}
	wantGroups := []SkillGroup{
		{Name: "shared", Skills: []string{"generic"}},
		{Name: "my-local", Skills: []string{"wstack-local"}},
	}
	if !reflect.DeepEqual(v.SkillGroups, wantGroups) {
		t.Fatalf("SkillGroups after PutExcept = %+v, want %+v", v.SkillGroups, wantGroups)
	}
	if text := read(t, filepath.Join(SkillPath("wstack-local"), "SKILL.md")); !strings.Contains(text, "Local work tool") {
		t.Fatalf("wstack-local content changed: %q", text)
	}
}
