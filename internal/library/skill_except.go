package library

import (
	"fmt"
	stdpath "path"
	"slices"
	"strings"
)

// CleanSkillPatterns trims, drops empty entries, deduplicates and sorts
// skill exclusion patterns, returning an error if any pattern is not valid
// path.Match syntax. Returns nil when no patterns remain.
func CleanSkillPatterns(patterns []string) ([]string, error) {
	if len(patterns) == 0 {
		return nil, nil
	}
	var out []string
	for _, p := range patterns {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if _, err := stdpath.Match(p, ""); err != nil {
			return nil, fmt.Errorf("invalid skill pattern %q: %w", p, err)
		}
		out = append(out, p)
	}
	if len(out) == 0 {
		return nil, nil
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}

// MatchesSkillPattern reports whether a skill name matches any pattern
// using path.Match glob syntax. Invalid patterns do not match; callers
// validating user input should call CleanSkillPatterns first.
func MatchesSkillPattern(name string, patterns []string) bool {
	for _, p := range patterns {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if ok, err := stdpath.Match(p, name); err == nil && ok {
			return true
		}
	}
	return false
}

// ExceptSkills returns a copy of b without skills matching patterns and
// without those skill names in SkillGroups (dropping any group left empty).
// Keeps non-nil empty slices as Collect produces them so hashes match.
func (b *Bundle) ExceptSkills(patterns []string) *Bundle {
	if b == nil || len(patterns) == 0 {
		return b
	}
	c := *b
	if b.Skills != nil {
		skills := make([]*CarriedSkill, 0, len(b.Skills))
		for _, s := range b.Skills {
			if s != nil && !MatchesSkillPattern(s.Name, patterns) {
				skills = append(skills, s)
			}
		}
		c.Skills = skills
	}
	if b.SkillGroups != nil {
		gs := make([]SkillGroup, 0, len(*b.SkillGroups))
		for _, g := range *b.SkillGroups {
			names := slices.DeleteFunc(slices.Clone(g.Skills), func(n string) bool {
				return MatchesSkillPattern(n, patterns)
			})
			if len(names) > 0 {
				gs = append(gs, SkillGroup{Name: g.Name, Skills: names})
			}
		}
		c.SkillGroups = &gs
	}
	return &c
}

// WithSkillsOf returns a copy of b whose skills matching patterns (and
// their SkillGroups memberships) come from from rather than b. Local
// skills matching patterns are always stripped from b even when from is
// nil or leaves PartSkills out.
func (b *Bundle) WithSkillsOf(from *Bundle, patterns []string) *Bundle {
	if b == nil || len(patterns) == 0 || b.Leaves(PartSkills) {
		return b
	}
	out := *b.ExceptSkills(patterns)
	if from == nil || from.Leaves(PartSkills) {
		return &out
	}
	skills := slices.Clone(out.Skills)
	if skills == nil && len(from.Skills) > 0 {
		skills = []*CarriedSkill{}
	}
	for _, s := range from.Skills {
		if s != nil && MatchesSkillPattern(s.Name, patterns) {
			skills = append(skills, s)
		}
	}
	slices.SortFunc(skills, func(a, b *CarriedSkill) int { return strings.Compare(a.Name, b.Name) })
	out.Skills = skills
	out.SkillGroups = mergeGroupsFrom(out.SkillGroups, from.SkillGroups, func(n string) bool {
		return MatchesSkillPattern(n, patterns)
	})
	return &out
}

// MergeUnexcludedSkills merges skills that matched wasExcept and no longer
// match nowExcept from local and remote into base, keeping local's copy on
// a name both sides have and carrying their SkillGroups memberships.
// Returns base itself when no skill or group entry is newly un-excluded.
func MergeUnexcludedSkills(base, local, remote *Bundle, wasExcept, nowExcept []string) *Bundle {
	if base == nil || base.Leaves(PartSkills) || len(wasExcept) == 0 || slices.Equal(wasExcept, nowExcept) {
		return base
	}
	back := func(name string) bool {
		return MatchesSkillPattern(name, wasExcept) && !MatchesSkillPattern(name, nowExcept)
	}
	localSkills := map[string]*CarriedSkill{}
	if local != nil && !local.Leaves(PartSkills) {
		for _, s := range local.Skills {
			if s != nil && back(s.Name) {
				localSkills[s.Name] = s
			}
		}
	}
	remoteSkills := map[string]*CarriedSkill{}
	if remote != nil && !remote.Leaves(PartSkills) {
		for _, s := range remote.Skills {
			if s != nil && back(s.Name) && localSkills[s.Name] == nil {
				remoteSkills[s.Name] = s
			}
		}
	}
	hasGroup := func(b *Bundle) bool {
		if b == nil || b.Leaves(PartSkills) || b.SkillGroups == nil {
			return false
		}
		for _, g := range *b.SkillGroups {
			if slices.ContainsFunc(g.Skills, back) {
				return true
			}
		}
		return false
	}
	if len(localSkills) == 0 && len(remoteSkills) == 0 && !hasGroup(local) && !hasGroup(remote) {
		return base
	}

	out := *base
	var skills []*CarriedSkill
	if base.Skills != nil || len(localSkills) > 0 || len(remoteSkills) > 0 {
		skills = make([]*CarriedSkill, 0, len(base.Skills)+len(localSkills)+len(remoteSkills))
		for _, s := range base.Skills {
			if s != nil && !back(s.Name) {
				skills = append(skills, s)
			}
		}
		for _, s := range localSkills {
			skills = append(skills, s)
		}
		for _, s := range remoteSkills {
			skills = append(skills, s)
		}
		slices.SortFunc(skills, func(a, b *CarriedSkill) int { return strings.Compare(a.Name, b.Name) })
	}
	out.Skills = skills

	if base.SkillGroups != nil {
		gs := make([]SkillGroup, 0, len(*base.SkillGroups))
		for _, g := range *base.SkillGroups {
			names := slices.DeleteFunc(slices.Clone(g.Skills), back)
			if len(names) > 0 {
				gs = append(gs, SkillGroup{Name: g.Name, Skills: names})
			}
		}
		out.SkillGroups = &gs
	}
	if local != nil && !local.Leaves(PartSkills) {
		out.SkillGroups = mergeGroupsFrom(out.SkillGroups, local.SkillGroups, func(n string) bool {
			return back(n) && localSkills[n] != nil
		})
	}
	if remote != nil && !remote.Leaves(PartSkills) {
		out.SkillGroups = mergeGroupsFrom(out.SkillGroups, remote.SkillGroups, func(n string) bool {
			return back(n) && localSkills[n] == nil
		})
	}
	return &out
}

// mergeGroupsFrom restores into base the skills from from's groups that
// match pick, preserving group and skill positions from from.
func mergeGroupsFrom(base, from *[]SkillGroup, pick func(string) bool) *[]SkillGroup {
	if from == nil {
		return base
	}
	type pickedGroup struct {
		name   string
		from   []string
		skills []string
	}
	var picked []pickedGroup
	fromOrder := make([]string, 0, len(*from))
	for _, fg := range *from {
		fromOrder = append(fromOrder, fg.Name)
		var names []string
		for _, n := range fg.Skills {
			if pick(n) {
				names = append(names, n)
			}
		}
		if len(names) > 0 {
			picked = append(picked, pickedGroup{name: fg.Name, from: fg.Skills, skills: names})
		}
	}
	if len(picked) == 0 {
		return base
	}
	var gs []SkillGroup
	if base != nil {
		gs = make([]SkillGroup, len(*base))
		for i, g := range *base {
			gs[i] = SkillGroup{Name: g.Name, Skills: slices.Clone(g.Skills)}
		}
	}
	in := map[string]bool{}
	for _, g := range gs {
		for _, s := range g.Skills {
			in[s] = true
		}
	}
	var addedNames []string
	addedByName := map[string]SkillGroup{}
	for _, pg := range picked {
		var want []string
		for _, s := range pg.skills {
			if !in[s] {
				in[s] = true
				want = append(want, s)
			}
		}
		if len(want) == 0 {
			continue
		}
		if i := slices.IndexFunc(gs, func(g SkillGroup) bool { return g.Name == pg.name }); i >= 0 {
			gs[i].Skills = withPlaces(gs[i].Skills, pg.from, want)
		} else {
			addedNames = append(addedNames, pg.name)
			addedByName[pg.name] = SkillGroup{Name: pg.name, Skills: want}
		}
	}
	if len(addedNames) > 0 {
		curOrder := make([]string, len(gs))
		byName := make(map[string]SkillGroup, len(gs)+len(addedNames))
		for i, g := range gs {
			curOrder[i] = g.Name
			byName[g.Name] = g
		}
		for k, g := range addedByName {
			byName[k] = g
		}
		order := withPlaces(curOrder, fromOrder, addedNames)
		reordered := make([]SkillGroup, 0, len(order))
		for _, name := range order {
			if g, ok := byName[name]; ok {
				reordered = append(reordered, g)
			}
		}
		gs = reordered
	}
	return &gs
}

// withPlaces returns order with ids inserted at the positions from gives
// them: each after the preceding entry of from already in order, or first.
func withPlaces(order, from, ids []string) []string {
	out := slices.Clone(order)
	put := map[string]bool{}
	for _, id := range ids {
		put[id] = true
	}
	at := 0
	for _, id := range from {
		if !put[id] {
			if i := slices.Index(out, id); i >= 0 {
				at = i + 1
			}
			continue
		}
		if slices.Contains(out, id) {
			continue
		}
		out = slices.Insert(out, at, id)
		at++
	}
	return out
}
