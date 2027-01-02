package requirements

import (
	"slices"
	"strings"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/python"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/snapshot"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/toml"
)

// maxConfig is the size up to which the configuration of a project is read, in bytes.
const maxConfig = 2_000_000

var configs = []string{"strictdoc_config.py", "strictdoc.toml"}

// Projects are the StrictDoc projects of the repository: folders with a configuration, and which documents belong to them.
type Projects struct {
	configs map[string]string // by the folder, "." is the top one
	known   map[string]string // the project of a folder
	wanted  map[string]bool
	masks   map[string]masks
}

type masks struct{ include, exclude []mask }

// folderOf a file, as it is a key in Projects.
func folderOf(path string) string {
	if at := strings.LastIndexByte(path, '/'); at >= 0 {
		return path[:at]
	}
	return "."
}

// NewProjects also reads which documents the changed projects include.
func NewProjects(s *snapshot.Snapshot) (*Projects, error) {
	names, err := s.Names()
	if err != nil {
		return nil, err
	}
	touched, err := s.TouchedFiles()
	if err != nil {
		return nil, err
	}
	p := &Projects{map[string]string{}, map[string]string{}, map[string]bool{}, map[string]masks{}}
	for _, path := range names {
		if slices.Contains(configs, path[strings.LastIndexByte(path, '/')+1:]) {
			p.configs[folderOf(path)] = path
		}
	}
	for _, path := range touched {
		p.wanted[p.Of(path)] = true
	}
	for root := range p.wanted {
		path, exists := p.configs[root]
		if !exists {
			continue
		}
		// Only from the state before the change, so that a pull request cannot hide a document. Without a pull request, the
		// present state is the trusted one.
		var data []byte
		if s.IsWhole() {
			data, err = s.Content(path)
		} else {
			data, _, err = s.BaseContent(path)
		}
		if err != nil {
			return nil, err
		}
		if len(data) <= maxConfig {
			p.masks[root] = masksIn(path, snapshot.Decode(data))
		}
	}
	return p, nil
}

// Of gives the project of a file: the folder with the nearest configuration above it, or nothing.
func (p *Projects) Of(path string) string {
	if len(p.configs) == 0 {
		return ""
	}
	folder := folderOf(path)
	if known, ok := p.known[folder]; ok {
		return known
	}
	found := ""
	for next := folder; ; next = folderOf(next) {
		if _, ok := p.configs[next]; ok {
			found = next
			break
		}
		if next == "." {
			break
		}
	}
	p.known[folder] = found
	return found
}

// chosen says whether a document belongs to a project that the change touches.
func (p *Projects) chosen(path string) bool {
	root := p.Of(path)
	if !p.wanted[root] {
		return false
	}
	inside := path
	if root != "" && root != "." {
		inside = strings.TrimPrefix(path, root+"/")
	}
	fits := func(one mask) bool { return one.matches(inside) }
	given := p.masks[root]
	return (len(given.include) == 0 || slices.ContainsFunc(given.include, fits)) && !slices.ContainsFunc(given.exclude, fits)
}

// masksIn a configuration say which documents it includes and excludes. A program is only read and never run. What cannot be
// read chooses nothing, so that every document counts.
func masksIn(path, text string) masks {
	const include, exclude = "include_doc_paths", "exclude_doc_paths"
	found := map[string][]string{}
	if strings.HasSuffix(path, ".toml") {
		top, err := toml.Read(text)
		if err != nil {
			return masks{}
		}
		if project, ok := top.Get("project").(*toml.Table); ok {
			for _, name := range []string{include, exclude} {
				list, _ := project.Get(name).([]any)
				for _, one := range list {
					if item, ok := one.(string); ok {
						found[name] = append(found[name], item)
					}
				}
			}
		}
	} else if program, err := python.Parse(text); err != nil {
		return masks{}
	} else if found, err = program.Lists(include, exclude); err != nil {
		return masks{}
	}
	of := func(name string) (all []mask) {
		for _, one := range found[name] {
			all = append(all, newMask(one))
		}
		return all
	}
	return masks{of(include), of(exclude)}
}
