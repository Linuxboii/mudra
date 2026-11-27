package fim

import (
	"bufio"
	"fmt"
	"os"
	"path"
	"regexp"
	"strings"
)

// Matcher decides whether a slash-separated relative path is ignored.
//
// Pattern rules (a small subset of .gitignore):
//   - a pattern without '/' matches any path component ("*.log", "node_modules")
//   - a pattern with '/' is anchored to the root ("build/out", "logs/*.gz")
//   - "**" matches across directories ("**/cache/**", "src/**/*.tmp")
//   - a trailing '/' matches directories only ("tmp/")
//   - a leading '!' re-includes a previously ignored path
type Matcher struct {
	rules []rule
}

type rule struct {
	raw     string
	re      *regexp.Regexp
	anyComp bool
	dirOnly bool
	negate  bool
}

// NewMatcher compiles the given patterns.
func NewMatcher(patterns []string) (*Matcher, error) {
	m := &Matcher{}
	for _, p := range patterns {
		if err := m.Add(p); err != nil {
			return nil, err
		}
	}
	return m, nil
}

// Add compiles one pattern. Blank lines and '#' comments are skipped.
func (m *Matcher) Add(p string) error {
	p = strings.TrimSpace(p)
	if p == "" || strings.HasPrefix(p, "#") {
		return nil
	}
	r := rule{raw: p}
	if strings.HasPrefix(p, "!") {
		r.negate = true
		p = p[1:]
	}
	if strings.HasSuffix(p, "/") {
		r.dirOnly = true
		p = strings.TrimSuffix(p, "/")
	}
	p = strings.TrimPrefix(p, "./")
	if strings.HasPrefix(p, "/") {
		p = strings.TrimPrefix(p, "/")
	} else if !strings.Contains(p, "/") {
		r.anyComp = true
	}
	re, err := globToRegexp(p)
	if err != nil {
		return fmt.Errorf("bad ignore pattern %q: %w", r.raw, err)
	}
	r.re = re
	m.rules = append(m.rules, r)
	return nil
}

// LoadFile adds patterns from a file, one per line.
func (m *Matcher) LoadFile(name string) error {
	f, err := os.Open(name)
	if err != nil {
		return err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if err := m.Add(sc.Text()); err != nil {
			return err
		}
	}
	return sc.Err()
}

// Patterns returns the raw patterns in order.
func (m *Matcher) Patterns() []string {
	if m == nil {
		return nil
	}
	out := make([]string, 0, len(m.rules))
	for _, r := range m.rules {
		out = append(out, r.raw)
	}
	return out
}

// Ignored reports whether rel (slash-separated) is ignored.
func (m *Matcher) Ignored(rel string, isDir bool) bool {
	if m == nil {
		return false
	}
	ignored := false
	for _, r := range m.rules {
		if r.dirOnly && !isDir {
			continue
		}
		var hit bool
		if r.anyComp {
			hit = r.re.MatchString(path.Base(rel))
		} else {
			hit = r.re.MatchString(rel)
		}
		if hit {
			ignored = !r.negate
		}
	}
	return ignored
}

func globToRegexp(glob string) (*regexp.Regexp, error) {
	var b strings.Builder
	b.WriteString("^")
	for i := 0; i < len(glob); i++ {
		c := glob[i]
		switch c {
		case '*':
			if i+1 < len(glob) && glob[i+1] == '*' {
				i++
				if i+1 < len(glob) && glob[i+1] == '/' {
					i++
					b.WriteString("(?:.*/)?")
				} else {
					b.WriteString(".*")
				}
			} else {
				b.WriteString("[^/]*")
			}
		case '?':
			b.WriteString("[^/]")
		case '[':
			j := strings.IndexByte(glob[i:], ']')
			if j < 0 {
				return nil, fmt.Errorf("unclosed '['")
			}
			class := glob[i+1 : i+j]
			if strings.HasPrefix(class, "!") {
				class = "^" + class[1:]
			}
			b.WriteString("[" + strings.ReplaceAll(class, `\`, `\\`) + "]")
			i += j
		default:
			b.WriteString(regexp.QuoteMeta(string(c)))
		}
	}
	b.WriteString("$")
	return regexp.Compile(b.String())
}
