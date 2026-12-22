// Package workspace finds existing workspaces. There is no registry: a
// workspace is a conditional include in the global git config whose target
// is a workspace config holding a deskhat section.
package workspace

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/gadfly666/deskhat/internal/gitconfig"
)

// ConfigName is the git config file a workspace keeps in its folder.
const ConfigName = ".gitconfig"

// Workspace is one workspace folder.
type Workspace struct {
	Dir    string // the folder, as the includeIf names it, without a trailing slash
	Config string // its git config file
}

// IncludeKey is the global git config key binding dir to its config.
func IncludeKey(dir string) string {
	return "includeIf.gitdir:" + dir + "/.path"
}

// List returns every workspace the global git config points to.
func List() ([]Workspace, error) {
	entries, err := gitconfig.Global().GetRegexp(`^includeif\.gitdir:.*\.path$`)
	if err != nil {
		return nil, err
	}
	var out []Workspace
	for _, e := range entries {
		pattern := strings.TrimSuffix(strings.TrimPrefix(e.Key, "includeif.gitdir:"), ".path")
		dir, ok := strings.CutSuffix(pattern, "/")
		if !ok || !filepath.IsAbs(dir) || e.Value != filepath.Join(dir, ConfigName) {
			continue // not in the form setup writes: the user's own include
		}
		owned, err := gitconfig.File(e.Value).GetRegexp(`^deskhat\.`)
		if err != nil {
			continue // missing or unreadable config: not a live workspace
		}
		if len(owned) > 0 {
			out = append(out, Workspace{Dir: dir, Config: e.Value})
		}
	}
	return out, nil
}

// CheckNesting refuses dir when it is inside, or contains, a workspace
// other than itself, and names that workspace.
func CheckNesting(dir string, existing []Workspace) error {
	for _, w := range existing {
		switch {
		case w.Dir == dir:
		case within(dir, w.Dir):
			return fmt.Errorf("%s is inside the workspace %s; workspaces don't nest", dir, w.Dir)
		case within(w.Dir, dir):
			return fmt.Errorf("%s contains the workspace %s; workspaces don't nest", dir, w.Dir)
		}
	}
	return nil
}

// Containing is the workspace that dir is in or is, if any.
func Containing(dir string, all []Workspace) (Workspace, bool) {
	for _, w := range all {
		if dir == w.Dir || within(dir, w.Dir) {
			return w, true
		}
	}
	return Workspace{}, false
}

// within reports whether path is strictly inside dir.
func within(path, dir string) bool {
	return strings.HasPrefix(path, strings.TrimSuffix(dir, "/")+"/")
}
