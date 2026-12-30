package remote

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

// routeFile is OpenTunnel's route file of our profile, which its service reads again when it changes.
func routeFile() string {
	dir := os.Getenv("XDG_CONFIG_HOME")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return ""
		}
		dir = filepath.Join(home, ".config")
	}
	return filepath.Join(dir, "opentunnel", Profile+".toml")
}

// routes are the file's entries: a "host:port" string, or a table when a route has options.
type routes map[string]any

func readRoutes(file string) (routes, error) {
	b, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		return routes{}, nil
	}
	if err != nil {
		return nil, err
	}
	var doc struct {
		Routes routes `toml:"routes"`
	}
	if err := toml.Unmarshal(b, &doc); err != nil {
		return nil, fmt.Errorf("%s does not parse (%w); fix or delete it", file, err)
	}
	if doc.Routes == nil {
		doc.Routes = routes{}
	}
	return doc.Routes, nil
}

func routeTarget(v any) string {
	switch r := v.(type) {
	case string:
		return r
	case map[string]any:
		s, _ := r["target"].(string)
		return s
	}
	return ""
}

func sortedNames(all routes) []string {
	names := make([]string, 0, len(all))
	for n := range all {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// loopbackPort is the port of a route to this computer, 0 for any other target.
func loopbackPort(target string) int {
	port, ok := strings.CutPrefix(target, "127.0.0.1:")
	n, err := strconv.Atoi(port)
	if !ok || err != nil || n <= 0 || n > 65535 {
		return 0
	}
	return n
}

var (
	hexName     = regexp.MustCompile(`^[0-9a-f]{16}$`) // what we made before names had the brand
	brandSuffix = regexp.MustCompile(`^[a-z2-7]{8}$`)
)

// newRouteName makes the name the address starts with. 40 random bits: hosts are in public
// certificate logs, so a name anybody can guess would list who runs naviClaude.
func newRouteName() string {
	for {
		if n := Profile + "-" + strings.ToLower(rand.Text()[:8]); ourName(n) {
			return n
		}
	}
}

// ourName reports a name we made. The digit tells it from one somebody chose, such as naviclaude-frontend.
func ourName(name string) bool {
	if s, ok := strings.CutPrefix(name, Profile+"-"); ok {
		return brandSuffix.MatchString(s) && strings.ContainsAny(s, "234567")
	}
	return hexName.MatchString(name)
}

// stale reports a route of the kind we make, a random name to a port of this computer, that
// leads nowhere now. Left in the file it would serve whatever opens that port later.
func stale(name string, route any) bool {
	port := loopbackPort(routeTarget(route))
	return ourName(name) && port != 0 && !listening(port)
}

// ensureRoute makes the file route a name to our port and returns that name, and drops the
// stale routes. The name remembered wins; without one a route to the port, or a stale one, is taken.
func ensureRoute(file, name string, port int) (string, error) {
	if file == "" {
		return "", errors.New("cannot tell where OpenTunnel keeps its routes: no home directory")
	}
	target := "127.0.0.1:" + strconv.Itoa(port)
	all, err := readRoutes(file)
	if err != nil {
		return "", err
	}
	keep, changed := "", false
	if routeTarget(all[name]) == target {
		keep = name
	}
	for _, n := range sortedNames(all) {
		// Only with no name remembered is another route to the port taken for ours.
		if keep == "" && name == "" && routeTarget(all[n]) == target {
			keep = n
		}
	}
	if keep == "" {
		for _, n := range sortedNames(all) {
			if name == "" && stale(n, all[n]) {
				name = n // a phone may still know it
			}
		}
		if name == "" {
			name = newRouteName()
		}
		if t, ok := all[name].(map[string]any); ok {
			t["target"] = target
		} else {
			all[name] = target
		}
		keep, changed = name, true
	}
	for _, n := range sortedNames(all) {
		// A second random name to our port is a second address for the same page.
		if n != keep && (stale(n, all[n]) || (ourName(n) && routeTarget(all[n]) == target)) {
			delete(all, n)
			changed = true
		}
	}
	if !changed {
		return keep, nil
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return "", err
	}
	return keep, writePrivate(file, renderRoutes(all, sortedNames(all)))
}

// pruneRoutes drops the stale routes, ours included once our web server is stopped.
func pruneRoutes(file string) error {
	all, err := readRoutes(file)
	if err != nil || len(all) == 0 {
		return err
	}
	changed := false
	for _, n := range sortedNames(all) {
		if stale(n, all[n]) {
			delete(all, n)
			changed = true
		}
	}
	if !changed {
		return nil
	}
	return writePrivate(file, renderRoutes(all, sortedNames(all)))
}

// renderRoutes writes the file the way OpenTunnel does: one line per route.
func renderRoutes(all routes, names []string) []byte {
	var b strings.Builder
	b.WriteString("[routes]\n")
	for _, n := range names {
		key := n
		if strings.Trim(n, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_") != "" || n == "" {
			key = strconv.Quote(n)
		}
		val := strconv.Quote(routeTarget(all[n]))
		if t, ok := all[n].(map[string]any); ok {
			if pp, _ := t["proxy_protocol"].(string); pp != "" {
				val = "{ target = " + val + ", proxy_protocol = " + strconv.Quote(pp) + " }"
			}
		}
		b.WriteString(key + " = " + val + "\n")
	}
	return []byte(b.String())
}
