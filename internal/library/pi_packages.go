package library

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/tidwall/jsonc"

	"github.com/yetone/magpie/internal/agent"
	"github.com/yetone/magpie/internal/edit"
	"github.com/yetone/magpie/internal/redact"
)

// Pi's own packages, the user-wide npm and git entries declared in Pi's
// settings.json ("packages"), go with the library so another computer that
// syncs ends up with the same package declarations. Pi installs missing
// packages from those entries when it next starts; loose files in
// ~/.pi/agent/extensions and local path packages stay on this computer.
//
// Only adding: a package the other computer already lists under the same
// package identity (piSourceID) — enabled, disabled, filtered, or pinned
// to another version — stays as it is there, and a package removed on one
// computer is not removed on the others.
type PiPackages struct {
	// Packages are the portable, enabled npm and git entries from
	// settings.json's "packages", canonicalized and ordered by piSourceID.
	Packages []json.RawMessage `json:"packages,omitempty"`
}

func piSettingsPath() string {
	return filepath.Join(agent.PiDir(home()), "settings.json")
}

// readPiSettings reads Pi's settings.json (with JSONC support) and returns
// its raw bytes and parsed "packages" list. A missing or blank file yields
// nil, nil, nil; an unreadable file, invalid JSON, non-object root, or
// non-array "packages" returns an error (unknown, never empty).
func readPiSettings(path string) (raw []byte, pkgs []json.RawMessage, err error) {
	raw, err = edit.Read(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil, nil
		}
		return nil, nil, err
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return raw, nil, nil
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(jsonc.ToJSON(raw), &top); err != nil {
		return nil, nil, fmt.Errorf("%s: %w", path, err)
	}
	if top == nil {
		return nil, nil, fmt.Errorf("%s: top level is not an object", path)
	}
	r, ok := top["packages"]
	if !ok || bytes.Equal(bytes.TrimSpace(r), []byte("null")) {
		return raw, nil, nil
	}
	if err := json.Unmarshal(r, &pkgs); err != nil {
		return nil, nil, fmt.Errorf("%s: packages isn't a list: %w", path, err)
	}
	return raw, pkgs, nil
}

// PiPackageID returns the stable package identity (e.g. "npm:foo",
// "git:github.com/org/repo") and source string of a carried packages entry,
// or empty strings when raw is not a portable npm or git entry.
func PiPackageID(raw json.RawMessage) (id, source string) {
	pk, ok := piPackageOf(raw)
	if !ok || pk.Kind == "local" || pk.ID == "" {
		return "", ""
	}
	return pk.ID, pk.Source
}

// portablePiPackage validates one "packages" entry and returns its
// canonical JSON and package identity (piSourceID), or false when it stays
// on this computer: local paths, disabled entries, malformed specs, or
// sources/objects carrying credentials or local filesystem paths.
func portablePiPackage(raw json.RawMessage) (canonical json.RawMessage, id string, ok bool) {
	pk, valid := piPackageOf(raw)
	if !valid || !pk.On || pk.Kind == "local" || pk.ID == "" {
		return nil, "", false
	}
	if !piPortableSource(pk.Kind, pk.Source) {
		return nil, "", false
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		b, err := json.Marshal(pk.Source)
		if err != nil {
			return nil, "", false
		}
		return b, pk.ID, true
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var obj map[string]any
	if err := dec.Decode(&obj); err != nil || obj == nil {
		return nil, "", false
	}
	if !piObjectSafe(obj) {
		return nil, "", false
	}
	obj["source"] = pk.Source
	b, err := json.Marshal(obj)
	if err != nil {
		return nil, "", false
	}
	return b, pk.ID, true
}

// piPortableSource reports whether an npm or git package source is safe
// and portable across machines.
func piPortableSource(kind, source string) bool {
	if source == "" || strings.HasPrefix(source, "-") ||
		strings.ContainsFunc(source, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) {
		return false
	}
	if redact.Scrub(source) != source {
		return false
	}
	switch kind {
	case "npm":
		name, pin := piPackageName(source)
		return piNameRe.MatchString(name) && (pin == "" || piPinRe.MatchString(pin)) &&
			!strings.HasSuffix(source, "@")
	case "git":
		return piGitSourceSafe(source)
	}
	return false
}

// piGitSourceSafe reports whether a git package source names a portable
// repository with no embedded credentials or query parameters. Standard
// passwordless SSH usernames (ssh://git@host/... and git@host:org/repo)
// are allowed; http/https/git URLs with userinfo, any URL with a password,
// SCP-style credentials, and malformed URLs are rejected.
func piGitSourceSafe(source string) bool {
	raw := strings.TrimPrefix(source, "git:")
	if raw == "" || strings.HasPrefix(raw, "-") {
		return false
	}
	if strings.Contains(raw, "://") {
		u, err := url.Parse(raw)
		if err != nil || u.Opaque != "" || u.RawQuery != "" {
			return false
		}
		if u.User != nil {
			_, hasPW := u.User.Password()
			scheme := strings.ToLower(u.Scheme)
			if hasPW || (scheme != "ssh" && scheme != "git+ssh") {
				return false
			}
		}
	} else if strings.HasPrefix(raw, "git@") {
		hp := strings.TrimPrefix(raw, "git@")
		host, rest, ok := strings.Cut(hp, ":")
		if !ok || !piHostRe.MatchString(host) || rest == "" {
			return false
		}
	} else if strings.Contains(raw, ":") {
		// rejects SCP-style user:pass@host:path and unexpected schemes
		return false
	}
	host, gp := piGitPlace(source)
	if !piHostRe.MatchString(host) || gp == "" || strings.ContainsAny(gp, "@:\\") {
		return false
	}
	parts := strings.Split(gp, "/")
	if len(parts) < 2 {
		return false
	}
	for _, part := range parts {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	return true
}

func piObjectSafe(obj map[string]any) bool {
	for k, v := range obj {
		if k == "source" {
			continue
		}
		if piUnsafeKey(k) {
			return false
		}
		filter := slices.Contains(piFilterKeys, k)
		if !piValueSafe(v, filter) {
			return false
		}
	}
	return true
}

func piUnsafeKey(k string) bool {
	if redact.SecretName(k) || redact.SecretHeader(k) {
		return true
	}
	switch strings.ToLower(k) {
	case "headers", "path", "installpath", "installlocation", "dir", "file":
		return true
	}
	return false
}

func piValueSafe(v any, filter bool) bool {
	switch x := v.(type) {
	case string:
		if secretText(x) || userinfo.Regexp().MatchString(x) {
			return false
		}
		if filter && piFilterIsLocalPath(x) {
			return false
		}
	case []any:
		for _, e := range x {
			if !piValueSafe(e, filter) {
				return false
			}
		}
	case map[string]any:
		for k, e := range x {
			if piUnsafeKey(k) || !piValueSafe(k, false) || !piValueSafe(e, false) {
				return false
			}
		}
	}
	return true
}

func piFilterIsLocalPath(s string) bool {
	p := strings.TrimLeft(strings.TrimSpace(s), "+-!")
	if p == "" {
		return false
	}
	if strings.HasPrefix(p, "/") || strings.HasPrefix(p, `\`) ||
		strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) || p == "~" {
		return true
	}
	if len(p) >= 2 && ((p[0] >= 'A' && p[0] <= 'Z') || (p[0] >= 'a' && p[0] <= 'z')) && p[1] == ':' {
		return true
	}
	for _, seg := range strings.Split(strings.ReplaceAll(p, `\`, "/"), "/") {
		if seg == ".." {
			return true
		}
	}
	return false
}

// carriedPiPackages is this computer's portable, enabled Pi packages as
// they go, nil when there are none or settings.json can't be read: unknown
// is never carried as none.
func carriedPiPackages() *PiPackages {
	_, pkgs, err := readPiSettings(piSettingsPath())
	if err != nil || len(pkgs) == 0 {
		return nil
	}
	type item struct {
		id  string
		raw json.RawMessage
	}
	seen := map[string]bool{}
	var items []item
	for _, r := range pkgs {
		canon, id, ok := portablePiPackage(r)
		if !ok || seen[id] {
			continue
		}
		seen[id] = true
		items = append(items, item{id: id, raw: canon})
	}
	if len(items) == 0 {
		return nil
	}
	slices.SortFunc(items, func(a, b item) int { return strings.Compare(a.id, b.id) })
	out := make([]json.RawMessage, len(items))
	for i, it := range items {
		out[i] = it.raw
	}
	return &PiPackages{Packages: out}
}

// piPackagesChanged is when Pi's settings.json last changed, zero when
// there is none. Pi keeps packages in settings.json alongside model and
// theme picks (unlike Claude Code's separate plugin records), so editing
// those also bumps this mtime; davsync only consults library.Changed() to
// break ties when both sides already changed the library hash, so a model
// edit alone never triggers a library sync.
func piPackagesChanged() time.Time {
	if fi, err := os.Stat(piSettingsPath()); err == nil {
		return fi.ModTime()
	}
	return time.Time{}
}

// putPiPackages adds to Pi's settings.json the portable packages pp carries
// that are not already listed under the same piSourceID, patching only the
// "packages" key (preserving JSONC comments and all other settings) and
// keeping a backup of the replaced file. Existing entries — enabled,
// disabled, filtered, or pinned to another version — stay as they are. An
// unreadable or malformed settings.json is left untouched.
func putPiPackages(pp *PiPackages, kept *backups) error {
	if pp == nil || len(pp.Packages) == 0 {
		return nil
	}
	// Put holds library.mu; none of piMu's holders in piext.go, pimarket.go,
	// or ctxmode_update.go acquire library.mu, so mu -> piMu cannot deadlock.
	piMu.Lock()
	defer piMu.Unlock()
	p := piSettingsPath()
	raw, pkgs, err := readPiSettings(p)
	if err != nil {
		log.Printf("library: Pi's packages not added: %v", err)
		return nil
	}
	have := map[string]bool{}
	for _, r := range pkgs {
		if pk, ok := piPackageOf(r); ok && pk.ID != "" {
			have[pk.ID] = true
		}
	}
	var add []json.RawMessage
	for _, r := range pp.Packages {
		canon, id, ok := portablePiPackage(r)
		if !ok || have[id] {
			continue
		}
		have[id] = true
		add = append(add, canon)
	}
	if len(add) == 0 {
		return nil
	}
	next := append(slices.Clone(pkgs), add...)
	out, err := edit.PatchJSON(raw, []edit.KV{{Path: "packages", Value: next}}, nil)
	if err != nil {
		log.Printf("library: Pi's packages not added to %s: %v", p, err)
		return nil
	}
	if err := kept.keep("pi", p); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	return edit.WriteAtomic(p, out)
}
