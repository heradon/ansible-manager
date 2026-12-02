// Package inventory implements static Ansible inventory parsing, validation,
// graphical model conversion, and INI/YAML import/export.
package inventory

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

type Group struct {
	Hosts    map[string]map[string]any `yaml:"hosts,omitempty" json:"hosts,omitempty"`
	Vars     map[string]any            `yaml:"vars,omitempty" json:"vars,omitempty"`
	Children map[string]*Group         `yaml:"children,omitempty" json:"children,omitempty"`
}

type Document struct {
	All *Group `yaml:"all" json:"all"`
}

type ParsedGroup struct {
	Name     string         `json:"name"`
	Parent   string         `json:"parent,omitempty"`
	Path     string         `json:"path"`
	Vars     map[string]any `json:"vars"`
	Hosts    []string       `json:"hosts"`
	Children []string       `json:"children"`
}

type ParsedHost struct {
	Name      string         `json:"name"`
	Variables map[string]any `json:"variables"`
	Groups    []string       `json:"groups"`
	InAll     bool           `json:"in_all"`
}

type Parsed struct {
	AllVars   map[string]any          `json:"all_vars"`
	Groups    map[string]*ParsedGroup `json:"groups"`
	Hosts     map[string]*ParsedHost  `json:"hosts"`
	HostOrder []string                `json:"host_order"`
	Warnings  []string                `json:"warnings"`
}

// NewEmpty returns a valid empty inventory.
func NewEmpty() *Document {
	return &Document{All: &Group{
		Hosts:    map[string]map[string]any{},
		Vars:     map[string]any{},
		Children: map[string]*Group{},
	}}
}

// ParseYAML parses a static YAML inventory. Both the standard `all:` root and
// inventories with groups at the document root are accepted.
func ParseYAML(raw []byte) (*Document, error) {
	if strings.TrimSpace(string(raw)) == "" {
		return NewEmpty(), nil
	}
	var root map[string]any
	if err := yaml.Unmarshal(raw, &root); err != nil {
		return nil, fmt.Errorf("YAML syntax error: %w", err)
	}
	if root == nil {
		return NewEmpty(), nil
	}
	allRaw, hasAll := root["all"]
	if !hasAll {
		// Treat every root key as a group below all. This is accepted by
		// many static-inventory consumers and makes imports forgiving.
		allRaw = map[string]any{"children": root}
	}
	allMap, ok := allRaw.(map[string]any)
	if !ok {
		return nil, errors.New("inventory root `all` must be a mapping")
	}
	group, err := parseGroup(allMap, "all", 0)
	if err != nil {
		return nil, err
	}
	doc := &Document{All: group}
	if err := doc.Validate(); err != nil {
		return nil, err
	}
	return doc, nil
}

func parseGroup(m map[string]any, path string, depth int) (*Group, error) {
	if depth > 64 {
		return nil, errors.New("inventory group nesting is too deep")
	}
	g := &Group{
		Hosts:    map[string]map[string]any{},
		Vars:     map[string]any{},
		Children: map[string]*Group{},
	}
	for key, val := range m {
		switch key {
		case "hosts":
			if val == nil {
				continue
			}
			hosts, ok := val.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("%s.hosts must be a mapping", path)
			}
			for name, hv := range hosts {
				if err := validName(name); err != nil {
					return nil, fmt.Errorf("%s.hosts: %w", path, err)
				}
				vars := map[string]any{}
				if hv != nil {
					vm, ok := hv.(map[string]any)
					if !ok {
						return nil, fmt.Errorf("%s.hosts.%s must be a mapping or empty", path, name)
					}
					vars = vm
				}
				g.Hosts[name] = vars
			}
		case "vars":
			if val == nil {
				continue
			}
			vars, ok := val.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("%s.vars must be a mapping", path)
			}
			g.Vars = vars
		case "children":
			if val == nil {
				continue
			}
			children, ok := val.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("%s.children must be a mapping", path)
			}
			for name, cv := range children {
				if err := validName(name); err != nil {
					return nil, fmt.Errorf("%s.children: %w", path, err)
				}
				if strings.EqualFold(name, "all") {
					return nil, errors.New("the group `all` cannot be nested as a child")
				}
				cm, ok := cv.(map[string]any)
				if !ok {
					return nil, fmt.Errorf("%s.children.%s must be a mapping", path, name)
				}
				child, err := parseGroup(cm, path+".children."+name, depth+1)
				if err != nil {
					return nil, err
				}
				g.Children[name] = child
			}
		default:
			return nil, fmt.Errorf("unsupported inventory key %q under %s (allowed: hosts, vars, children)", key, path)
		}
	}
	return g, nil
}

func validName(name string) error {
	if strings.TrimSpace(name) == "" {
		return errors.New("names must not be empty")
	}
	if strings.ContainsAny(name, "\x00\r\n") {
		return fmt.Errorf("invalid character in name %q", name)
	}
	if len(name) > 253 {
		return fmt.Errorf("name %q is too long", name)
	}
	return nil
}

// Validate checks structural correctness, duplicate groups and cycles.
func (d *Document) Validate() error {
	if d == nil || d.All == nil {
		return errors.New("inventory must contain an `all` group")
	}
	seen := map[string]bool{}
	visiting := map[string]bool{}
	var walk func(g *Group, path string) error
	walk = func(g *Group, path string) error {
		if g == nil {
			return fmt.Errorf("group %s is empty", path)
		}
		if g.Hosts == nil {
			g.Hosts = map[string]map[string]any{}
		}
		if g.Vars == nil {
			g.Vars = map[string]any{}
		}
		if g.Children == nil {
			g.Children = map[string]*Group{}
		}
		for name, h := range g.Hosts {
			if err := validName(name); err != nil {
				return err
			}
			if h == nil {
				g.Hosts[name] = map[string]any{}
			}
		}
		names := make([]string, 0, len(g.Children))
		for name := range g.Children {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			if err := validName(name); err != nil {
				return err
			}
			lower := strings.ToLower(name)
			if strings.EqualFold(name, "all") {
				return errors.New("the group `all` cannot be nested")
			}
			if seen[lower] {
				return fmt.Errorf("group %q is defined more than once", name)
			}
			if visiting[lower] {
				return fmt.Errorf("cyclic group reference involving %q", name)
			}
			seen[lower] = true
			visiting[lower] = true
			if err := walk(g.Children[name], path+"/"+name); err != nil {
				return err
			}
			visiting[lower] = false
		}
		return nil
	}
	return walk(d.All, "all")
}

// MarshalYAML serializes canonically.
func (d *Document) MarshalYAML() ([]byte, error) {
	if err := d.Validate(); err != nil {
		return nil, err
	}
	return yaml.Marshal(d)
}

// ParseModel decodes the JSON representation used by the graphical editor.
func ParseModel(raw []byte) (*Document, error) {
	var d Document
	if err := json.Unmarshal(raw, &d); err != nil {
		return nil, fmt.Errorf("invalid inventory model: %w", err)
	}
	if d.All == nil {
		return nil, errors.New("inventory model must contain `all`")
	}
	if err := d.Validate(); err != nil {
		return nil, err
	}
	return &d, nil
}

// Flatten builds a view for the tree editor.
func (d *Document) Flatten() *Parsed {
	out := &Parsed{
		AllVars: map[string]any{},
		Groups:  map[string]*ParsedGroup{},
		Hosts:   map[string]*ParsedHost{},
	}
	if d == nil || d.All == nil {
		return out
	}
	out.AllVars = d.All.Vars
	all := &ParsedGroup{Name: "all", Path: "all", Vars: d.All.Vars, Hosts: sortedKeys(d.All.Hosts), Children: sortedGroupKeys(d.All.Children)}
	out.Groups["all"] = all
	for _, name := range all.Hosts {
		addHost(out, name, d.All.Hosts[name], "all", true)
	}
	var walk func(parentPath string, groups map[string]*Group, parentName string)
	walk = func(parentPath string, groups map[string]*Group, parentName string) {
		for _, name := range sortedGroupKeys(groups) {
			g := groups[name]
			path := parentPath + "/" + name
			pg := &ParsedGroup{
				Name: name, Parent: parentName, Path: path, Vars: g.Vars,
				Hosts: sortedKeys(g.Hosts), Children: sortedGroupKeys(g.Children),
			}
			out.Groups[name] = pg
			if parent, ok := out.Groups[parentName]; ok {
				// ensure visit order already includes child
				_ = parent
			}
			for _, hn := range pg.Hosts {
				addHost(out, hn, g.Hosts[hn], name, false)
			}
			walk(path, g.Children, name)
		}
	}
	walk("all", d.All.Children, "all")
	sort.Strings(out.HostOrder)
	return out
}

func addHost(p *Parsed, name string, vars map[string]any, group string, inAll bool) {
	h, ok := p.Hosts[name]
	if !ok {
		h = &ParsedHost{Name: name, Variables: map[string]any{}, Groups: []string{}, InAll: inAll}
		p.Hosts[name] = h
		p.HostOrder = append(p.HostOrder, name)
	}
	if vars != nil {
		for k, v := range vars {
			h.Variables[k] = v
		}
	}
	for _, existing := range h.Groups {
		if existing == group {
			return
		}
	}
	h.Groups = append(h.Groups, group)
	sort.Strings(h.Groups)
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func sortedGroupKeys(m map[string]*Group) []string { return sortedKeys(m) }

// HostNames returns all hosts from all groups, sorted.
func (d *Document) HostNames() []string {
	p := d.Flatten()
	return p.HostOrder
}

// ResolveTargets resolves a comma separated Ansible host pattern against the
// static inventory. It supports all, group names, and individual host names,
// plus "group:&group" intersections and "!host" exclusions.
func ResolveTargets(d *Document, pattern string) ([]string, error) {
	p := d.Flatten()
	pattern = strings.TrimSpace(pattern)
	if pattern == "" {
		pattern = "all"
	}
	result := map[string]bool{}
	includeSeen := false
	for _, rawPart := range strings.Split(pattern, ",") {
		part := strings.TrimSpace(rawPart)
		if part == "" {
			continue
		}
		exclude := strings.HasPrefix(part, "!")
		intersect := strings.HasPrefix(part, "&")
		part = strings.TrimLeft(part, "!&")
		if part == "" {
			return nil, fmt.Errorf("invalid target pattern %q", rawPart)
		}
		var set map[string]bool
		if strings.Contains(part, ":&") {
			bits := strings.Split(part, ":&")
			if len(bits) != 2 {
				return nil, fmt.Errorf("unsupported target pattern %q", part)
			}
			a, err := targetSet(p, strings.TrimSpace(bits[0]))
			if err != nil {
				return nil, err
			}
			b, err := targetSet(p, strings.TrimSpace(bits[1]))
			if err != nil {
				return nil, err
			}
			set = map[string]bool{}
			for h := range a {
				if b[h] {
					set[h] = true
				}
			}
		} else {
			var err error
			set, err = targetSet(p, part)
			if err != nil {
				return nil, err
			}
		}
		if exclude {
			for h := range set {
				delete(result, h)
			}
			continue
		}
		if intersect {
			if !includeSeen {
				result = set
				includeSeen = true
			} else {
				for h := range result {
					if !set[h] {
						delete(result, h)
					}
				}
			}
			continue
		}
		includeSeen = true
		for h := range set {
			result[h] = true
		}
	}
	if !includeSeen {
		for h := range p.Hosts {
			result[h] = true
		}
	}
	out := make([]string, 0, len(result))
	for h := range result {
		out = append(out, h)
	}
	sort.Strings(out)
	return out, nil
}

func targetSet(p *Parsed, name string) (map[string]bool, error) {
	out := map[string]bool{}
	if strings.EqualFold(name, "all") {
		for h := range p.Hosts {
			out[h] = true
		}
		return out, nil
	}
	if g, ok := p.Groups[name]; ok {
		collectGroupHosts(p, name, out, map[string]bool{})
		_ = g
		return out, nil
	}
	if _, ok := p.Hosts[name]; ok {
		out[name] = true
		return out, nil
	}
	return nil, fmt.Errorf("unknown host or group %q", name)
}

func collectGroupHosts(p *Parsed, group string, out, visited map[string]bool) {
	if visited[group] {
		return
	}
	visited[group] = true
	g, ok := p.Groups[group]
	if !ok {
		return
	}
	for _, h := range g.Hosts {
		out[h] = true
	}
	for _, child := range g.Children {
		collectGroupHosts(p, child, out, visited)
	}
}

// ParseINI parses a conventional static INI inventory.
func ParseINI(raw []byte) (*Document, error) {
	doc := NewEmpty()
	// Temporary group sections before linking children.
	type iniGroup struct {
		hosts    []string
		hostVars map[string]map[string]any
		vars     map[string]any
		children []string
	}
	groups := map[string]*iniGroup{}
	ensure := func(name string) *iniGroup {
		if g, ok := groups[name]; ok {
			return g
		}
		g := &iniGroup{hostVars: map[string]map[string]any{}, vars: map[string]any{}}
		groups[name] = g
		return g
	}
	section := "ungrouped"
	mode := "hosts"
	scanner := bufio.NewScanner(strings.NewReader(string(raw)))
	lineNo := 0
	for scanner.Scan() {
		lineNo++
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		if strings.HasPrefix(line, "[") {
			if !strings.HasSuffix(line, "]") {
				return nil, fmt.Errorf("line %d: malformed section header", lineNo)
			}
			header := strings.TrimSpace(line[1 : len(line)-1])
			mode = "hosts"
			if strings.HasSuffix(header, ":children") {
				section = strings.TrimSpace(strings.TrimSuffix(header, ":children"))
				mode = "children"
			} else if strings.HasSuffix(header, ":vars") {
				section = strings.TrimSpace(strings.TrimSuffix(header, ":vars"))
				mode = "vars"
			} else {
				section = header
			}
			if section == "" {
				return nil, fmt.Errorf("line %d: empty section name", lineNo)
			}
			ensure(section)
			continue
		}
		g := ensure(section)
		switch mode {
		case "vars":
			k, v, err := parseINIKeyValue(line)
			if err != nil {
				return nil, fmt.Errorf("line %d: %w", lineNo, err)
			}
			g.vars[k] = parseScalar(v)
		case "children":
			if err := validName(line); err != nil {
				return nil, fmt.Errorf("line %d: %w", lineNo, err)
			}
			g.children = append(g.children, line)
		default:
			fields := splitINIFields(line)
			if len(fields) == 0 {
				continue
			}
			name := fields[0]
			if err := validName(name); err != nil {
				return nil, fmt.Errorf("line %d: %w", lineNo, err)
			}
			g.hosts = append(g.hosts, name)
			vars := g.hostVars[name]
			if vars == nil {
				vars = map[string]any{}
				g.hostVars[name] = vars
			}
			for _, f := range fields[1:] {
				k, v, err := parseINIKeyValue(f)
				if err != nil {
					return nil, fmt.Errorf("line %d: %w", lineNo, err)
				}
				vars[k] = parseScalar(v)
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	// Build nested tree. Groups referenced as children but only declared via
	// child reference still exist.
	for name := range groups {
		if strings.EqualFold(name, "all") {
			continue
		}
		ensure(name)
	}
	var build func(name string, depth int) (*Group, error)
	build = func(name string, depth int) (*Group, error) {
		if depth > 64 {
			return nil, errors.New("group nesting is too deep")
		}
		ig, ok := groups[name]
		g := &Group{Hosts: map[string]map[string]any{}, Vars: map[string]any{}, Children: map[string]*Group{}}
		if ok {
			for _, h := range ig.hosts {
				g.Hosts[h] = ig.hostVars[h]
			}
			g.Vars = ig.vars
			for _, child := range ig.children {
				if strings.EqualFold(child, "all") {
					return nil, errors.New("group `all` cannot be a child")
				}
				cg, err := build(child, depth+1)
				if err != nil {
					return nil, err
				}
				g.Children[child] = cg
			}
		}
		return g, nil
	}
	// Determine which groups are nested so they are not duplicated at root.
	nested := map[string]bool{}
	for name, g := range groups {
		if name == "all" {
			continue
		}
		for _, child := range g.children {
			nested[child] = true
		}
	}
	for name, ig := range groups {
		if name == "all" {
			doc.All.Vars = ig.vars
			for _, h := range ig.hosts {
				doc.All.Hosts[h] = ig.hostVars[h]
			}
			for _, child := range ig.children {
				cg, err := build(child, 0)
				if err != nil {
					return nil, err
				}
				doc.All.Children[child] = cg
			}
		}
	}
	for name := range groups {
		if name == "all" || name == "ungrouped" || nested[name] || doc.All.Children[name] != nil {
			continue
		}
		g, err := build(name, 0)
		if err != nil {
			return nil, err
		}
		doc.All.Children[name] = g
	}
	if ug, ok := groups["ungrouped"]; ok {
		g := &Group{Hosts: map[string]map[string]any{}, Vars: ug.vars, Children: map[string]*Group{}}
		for _, h := range ug.hosts {
			g.Hosts[h] = ug.hostVars[h]
		}
		doc.All.Children["ungrouped"] = g
	}
	if err := doc.Validate(); err != nil {
		return nil, err
	}
	return doc, nil
}

func parseINIKeyValue(s string) (string, string, error) {
	idx := strings.IndexAny(s, "=")
	if idx < 0 {
		return "", "", fmt.Errorf("expected key=value, got %q", s)
	}
	key := strings.TrimSpace(s[:idx])
	val := strings.TrimSpace(s[idx+1:])
	if key == "" {
		return "", "", fmt.Errorf("empty variable key in %q", s)
	}
	return key, val, nil
}

func splitINIFields(line string) []string {
	var out []string
	var cur strings.Builder
	quote := rune(0)
	for _, r := range line {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			}
			cur.WriteRune(r)
		case r == '\'' || r == '"':
			quote = r
			cur.WriteRune(r)
		case r == ' ' || r == '\t':
			if cur.Len() > 0 {
				out = append(out, cur.String())
				cur.Reset()
			}
		default:
			cur.WriteRune(r)
		}
	}
	if cur.Len() > 0 {
		out = append(out, cur.String())
	}
	return out
}

func parseScalar(v string) any {
	v = strings.TrimSpace(v)
	if len(v) >= 2 && ((v[0] == '"' && v[len(v)-1] == '"') || (v[0] == '\'' && v[len(v)-1] == '\'')) {
		if v[0] == '"' {
			if unquoted, err := strconv.Unquote(v); err == nil {
				return unquoted
			}
		}
		return v[1 : len(v)-1]
	}
	var out any
	if err := yaml.Unmarshal([]byte(v), &out); err == nil {
		switch out.(type) {
		case nil, string, bool, int, int64, float64:
			return out
		}
	}
	return v
}

// ExportINI serializes the inventory as INI. Complex values are JSON encoded.
func (d *Document) ExportINI() ([]byte, error) {
	if err := d.Validate(); err != nil {
		return nil, err
	}
	var b strings.Builder
	var writeGroup func(name string, g *Group, includeHeader bool)
	writeGroup = func(name string, g *Group, includeHeader bool) {
		header := name
		if includeHeader {
			b.WriteString("[" + header + "]\n")
		}
		for _, h := range sortedKeys(g.Hosts) {
			b.WriteString(h)
			vars := g.Hosts[h]
			for _, k := range sortedKeys(vars) {
				b.WriteString(" " + k + "=" + iniValue(vars[k]))
			}
			b.WriteString("\n")
		}
		if includeHeader {
			b.WriteString("\n")
		}
		if len(g.Vars) > 0 {
			b.WriteString("[" + header + ":vars]\n")
			for _, k := range sortedKeys(g.Vars) {
				b.WriteString(k + "=" + iniValue(g.Vars[k]) + "\n")
			}
			b.WriteString("\n")
		}
		if len(g.Children) > 0 {
			b.WriteString("[" + header + ":children]\n")
			for _, child := range sortedGroupKeys(g.Children) {
				b.WriteString(child + "\n")
			}
			b.WriteString("\n")
		}
		for _, child := range sortedGroupKeys(g.Children) {
			writeGroup(child, g.Children[child], true)
		}
	}
	writeGroup("all", d.All, true)
	return []byte(b.String()), nil
}

func iniValue(v any) string {
	switch t := v.(type) {
	case string:
		if strings.ContainsAny(t, "\n\r") {
			raw, _ := json.Marshal(t)
			return string(raw)
		}
		return t
	case nil:
		return ""
	case bool:
		return strconv.FormatBool(t)
	case int:
		return strconv.Itoa(t)
	case int64:
		return strconv.FormatInt(t, 10)
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64)
	default:
		raw, _ := json.Marshal(t)
		return string(raw)
	}
}
