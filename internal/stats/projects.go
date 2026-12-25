package stats

import (
	"sort"
	"strings"
)

// maxProjects caps the Top Projects list.
const maxProjects = 8

// TopProjects labels and ranks directories by sessions then prompts, and keeps the first few.
// Directories without sessions are left out but still count for the labels.
func TopProjects(dirs []DirCount, home string) []ProjectCount {
	paths := make([]string, len(dirs))
	for i, d := range dirs {
		paths[i] = d.Dir
	}
	labels := ProjectLabels(paths, home)
	out := make([]ProjectCount, 0, len(dirs))
	for _, d := range dirs {
		if d.Sessions > 0 {
			out = append(out, ProjectCount{Name: labels[d.Dir], Sessions: d.Sessions, Prompts: d.Prompts})
		}
	}
	return rankProjects(out)
}

// rankProjects orders projects by sessions then prompts and cuts the list to maxProjects.
func rankProjects(out []ProjectCount) []ProjectCount {
	sort.Slice(out, func(i, j int) bool {
		if out[i].Sessions != out[j].Sessions {
			return out[i].Sessions > out[j].Sessions
		}
		if out[i].Prompts != out[j].Prompts {
			return out[i].Prompts > out[j].Prompts
		}
		return out[i].Name < out[j].Name
	})
	if len(out) > maxProjects {
		out = out[:maxProjects]
	}
	return out
}

// ProjectLabels gives each cwd the shortest trailing-path label no other cwd shares,
// rooted at "~" under home; other absolute paths shown in full keep their "/".
func ProjectLabels(cwds []string, home string) map[string]string {
	segs := make(map[string][]string, len(cwds))
	depth := make(map[string]int, len(cwds))
	var uniq []string
	for _, cwd := range cwds {
		if _, ok := segs[cwd]; !ok {
			segs[cwd] = pathSegments(cwd, home)
			depth[cwd] = 1
			uniq = append(uniq, cwd)
		}
	}
	cwds = uniq
	label := func(cwd string) string {
		s := segs[cwd]
		k := min(depth[cwd], len(s))
		l := strings.Join(s[len(s)-k:], "/")
		if k == len(s) && strings.HasPrefix(cwd, "/") && s[0] != "~" {
			l = "/" + l
		}
		return l
	}
	for {
		groups := map[string][]string{}
		for _, cwd := range cwds {
			groups[label(cwd)] = append(groups[label(cwd)], cwd)
		}
		grew := false
		for _, g := range groups {
			if len(g) < 2 {
				continue
			}
			for _, cwd := range g {
				if depth[cwd] < len(segs[cwd]) {
					depth[cwd]++
					grew = true
				}
			}
		}
		if !grew {
			break
		}
	}
	out := make(map[string]string, len(cwds))
	for _, cwd := range cwds {
		out[cwd] = label(cwd)
	}
	return out
}

func pathSegments(cwd, home string) []string {
	var segs []string
	rest := cwd
	if home != "" && (cwd == home || strings.HasPrefix(cwd, home+"/")) {
		segs = []string{"~"}
		rest = strings.TrimPrefix(cwd, home)
	}
	for _, p := range strings.Split(rest, "/") {
		if p != "" {
			segs = append(segs, p)
		}
	}
	if len(segs) == 0 {
		return []string{cwd}
	}
	return segs
}
