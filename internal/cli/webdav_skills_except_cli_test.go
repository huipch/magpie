package cli

import (
	"slices"
	"strings"
	"testing"

	"github.com/yetone/magpie/internal/davsync"
)

// CLI skills-except=<pattern,...|none> works on sync backends, normalizes and
// validates patterns, prints in status when non-empty, and carries over when
// switching backends.
func TestWebdavCmdSkillsExcept(t *testing.T) {
	webdavHome(t)
	srv := newDAVServer(t, "pw")
	piped(t, "pw", "correct horse")
	if err := webdavCmd([]string{"on", srv.url, "user=me"}); err != nil {
		t.Fatal(err)
	}

	status := func() string {
		t.Helper()
		out, err := stdoutOf(t, func() error { return webdavCmd(nil) })
		if err != nil {
			t.Fatal(err)
		}
		return out
	}

	// Default status has no skills exclusion note.
	if out := status(); strings.Contains(out, "skills not ") {
		t.Fatalf("unexpected skills exclusion in default status:\n%s", out)
	}

	// Set patterns with whitespace and duplicates: normalized, sorted, shown in status.
	if err := webdavCmd([]string{"set", "skills-except= wstack-*, a1 , wstack-* "}); err != nil {
		t.Fatal(err)
	}
	c, ok := davsync.Load()
	if !ok || !slices.Equal(c.SkillsExcept, []string{"a1", "wstack-*"}) {
		t.Fatalf("loaded SkillsExcept = %v, want [a1 wstack-*]", c.SkillsExcept)
	}
	if out := status(); !strings.Contains(out, "library (skills not a1, wstack-*)") {
		t.Fatalf("status missing skills-except summary:\n%s", out)
	}

	// Malformed glob rejected early without clobbering saved config.
	if err := webdavCmd([]string{"set", "skills-except=[bad"}); err == nil || !strings.Contains(err.Error(), "invalid skill pattern") {
		t.Fatalf("invalid glob error = %v", err)
	}
	if c, _ := davsync.Load(); !slices.Equal(c.SkillsExcept, []string{"a1", "wstack-*"}) {
		t.Fatalf("invalid glob altered saved SkillsExcept = %v", c.SkillsExcept)
	}

	// Switching backends carries SkillsExcept over.
	if err := webdavCmd([]string{"set", "skills-except=wstack-*,a1"}); err != nil {
		t.Fatal(err)
	}
	piped(t, "s3-secret")
	_ = s3Cmd([]string{"on", "s3://bucket/prefix", "access-key-id=AKIAEXAMPLE", "endpoint=" + srv.url})
	if c, ok := davsync.Load(); !ok || !c.S3() || !slices.Equal(c.SkillsExcept, []string{"a1", "wstack-*"}) {
		t.Fatalf("switching to s3 lost SkillsExcept: ok=%v s3=%v skillsExcept=%v", ok, c.S3(), c.SkillsExcept)
	}

	// Switch back to webdav and clear with none.
	if err := webdavCmd([]string{"on"}); err != nil {
		t.Fatal(err)
	}
	if c, _ := davsync.Load(); !slices.Equal(c.SkillsExcept, []string{"a1", "wstack-*"}) {
		t.Fatalf("switching back to webdav lost SkillsExcept: %v", c.SkillsExcept)
	}
	if err := webdavCmd([]string{"set", "skills-except=none"}); err != nil {
		t.Fatal(err)
	}
	if c, _ := davsync.Load(); len(c.SkillsExcept) != 0 {
		t.Fatalf("skills-except=none left %v", c.SkillsExcept)
	}
	if out := status(); strings.Contains(out, "skills not ") {
		t.Fatalf("status still shows skills-except after none:\n%s", out)
	}

	// Every backend documents skills-except in usage and unknown-field errors,
	// and rejects malformed globs in syncSet.
	for _, k := range []syncKind{webdavKind, s3Kind, azureKind, driveKind, githubKind} {
		if !strings.Contains(k.usage, "skills-except") {
			t.Errorf("%s usage missing skills-except", k.cmd)
		}
		if err := syncSet(k, []string{"colour=red"}, true); err == nil || !strings.Contains(err.Error(), "skills-except") {
			t.Errorf("%s unknown-field error missing skills-except: %v", k.cmd, err)
		}
		if err := syncSet(k, []string{"skills-except=[bad"}, true); err == nil || !strings.Contains(err.Error(), "invalid skill pattern") {
			t.Errorf("%s did not reject invalid skills-except glob: %v", k.cmd, err)
		}
	}
}
