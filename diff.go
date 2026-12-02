package wirecheck

import (
	"fmt"
	"sort"
	"strings"
)

// Severity ranks how likely a change is to break existing clients.
type Severity int

// Severities, from least to most severe.
const (
	Info Severity = iota
	Warning
	Potential
	Breaking
)

var severityNames = [...]string{"info", "warning", "potential", "breaking"}

func (s Severity) String() string {
	if s >= 0 && int(s) < len(severityNames) {
		return severityNames[s]
	}
	return fmt.Sprintf("Severity(%d)", int(s))
}

// MarshalText encodes s as its name.
func (s Severity) MarshalText() ([]byte, error) { return []byte(s.String()), nil }

// ParseSeverity parses a severity name: "info", "warning", "potential" or "breaking".
func ParseSeverity(name string) (Severity, error) {
	for i, n := range severityNames {
		if n == name {
			return Severity(i), nil
		}
	}
	return 0, fmt.Errorf("unknown severity %q (want info, warning, potential or breaking)", name)
}

// Change is one difference between two schemas.
type Change struct {
	Severity Severity `json:"severity"`
	// Rule identifies the kind of change, such as "field-removed".
	Rule string `json:"rule"`
	// Path locates the change, such as "api.Order.items[].price".
	// "[]" marks an array element and "{}" a map value.
	Path    string `json:"path"`
	Message string `json:"message"`
}

func (c Change) String() string {
	return fmt.Sprintf("%s %s %s: %s", c.Severity, c.Rule, c.Path, c.Message)
}

// Diff compares the old and new schemas and returns the changes, most
// severe first. Endpoints are compared by route, then every root of old is
// checked against the type of the same name in new. A type that changed is
// reported once, at the first path that reaches it, so a change to a
// response type is reported under its endpoint.
func Diff(old, new *Schema) []Change {
	d := &differ{old: old, new: new, seen: map[string]bool{}}
	for _, s := range []struct {
		schema  *Schema
		version string
	}{{old, "old"}, {new, "new"}} {
		for pkg, msg := range s.schema.Skipped {
			d.add(Warning, "package-not-checked", pkg,
				"package could not be loaded in the %s version, so its types were not checked: %s", s.version, msg)
		}
		for pkg, msg := range s.schema.Incomplete {
			d.add(Warning, "package-has-errors", pkg,
				"package does not compile in the %s version; results for it may be incomplete: %s", s.version, msg)
		}
	}
	d.endpoints()
	oldRoots := map[string]bool{}
	for _, key := range old.Roots {
		oldRoots[key] = true
		path := displayName(key)
		if _, skipped := new.Skipped[pkgOf(key)]; skipped {
			continue
		}
		if _, ok := new.Types[key]; !ok {
			d.add(Breaking, "type-removed", path, "type %s no longer exists", path)
			continue
		}
		d.compare(path, rootRef(old, key), rootRef(new, key))
	}
	for _, key := range new.Roots {
		if _, skipped := old.Skipped[pkgOf(key)]; skipped {
			continue
		}
		if !oldRoots[key] {
			d.add(Info, "type-added", displayName(key), "new type")
		}
	}
	sort.SliceStable(d.changes, func(i, j int) bool {
		a, b := d.changes[i], d.changes[j]
		if a.Severity != b.Severity {
			return a.Severity > b.Severity
		}
		return a.Path < b.Path
	})
	return d.changes
}

func rootRef(s *Schema, key string) *Type {
	t := s.Types[key]
	if t.Kind == KindObject {
		return &Type{Kind: KindObject, Ref: key}
	}
	return t
}

// displayName shortens "example.com/api.User" to "api.User".
func displayName(key string) string {
	head := key
	if i := strings.IndexByte(head, '['); i >= 0 {
		head = head[:i]
	}
	if i := strings.LastIndexByte(head, '/'); i >= 0 {
		return key[i+1:]
	}
	return key
}

type differ struct {
	old, new *Schema
	seen     map[string]bool // pairs of object definitions already compared
	changes  []Change
	// request is set while comparing a request body: the server decodes it,
	// so removed fields and case changes matter less, and omitempty and
	// nullability not at all.
	request bool
}

func (d *differ) endpoints() {
	for _, route := range sortedKeys(d.old.Endpoints) {
		oe := d.old.Endpoints[route]
		ne, ok := d.new.Endpoints[route]
		if !ok {
			if _, skipped := d.new.Skipped[oe.Pkg]; !skipped {
				d.add(Breaking, "endpoint-removed", route, "endpoint no longer found (registered at %s)", oe.Pos)
			}
			continue
		}
		switch {
		case oe.Request != nil && ne.Request != nil:
			d.request = true
			d.compare(route+" [request]", oe.Request, ne.Request)
			d.request = false
		case oe.Request != nil:
			d.add(Potential, "request-body-removed", route+" [request]", "handler no longer reads a JSON request body")
		case ne.Request != nil:
			d.add(Potential, "request-body-added", route+" [request]", "handler now reads a JSON request body")
		}
		for _, status := range sortedKeys(oe.Responses) {
			path := route + " [" + status + "]"
			nr, ok := ne.Responses[status]
			if !ok {
				d.add(Potential, "status-removed", path, "no longer responds with status %s", status)
				continue
			}
			d.compare(path, oe.Responses[status], nr)
		}
		for _, status := range sortedKeys(ne.Responses) {
			if _, ok := oe.Responses[status]; !ok {
				d.add(Info, "status-added", route+" ["+status+"]", "now also responds with status %s", status)
			}
		}
	}
	for _, route := range sortedKeys(d.new.Endpoints) {
		if _, ok := d.old.Endpoints[route]; !ok {
			if _, skipped := d.old.Skipped[d.new.Endpoints[route].Pkg]; !skipped {
				d.add(Info, "endpoint-added", route, "new endpoint (registered at %s)", d.new.Endpoints[route].Pos)
			}
		}
	}
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func (d *differ) add(sev Severity, rule, path, format string, args ...any) {
	d.changes = append(d.changes, Change{
		Severity: sev,
		Rule:     rule,
		Path:     path,
		Message:  fmt.Sprintf(format, args...),
	})
}

func (d *differ) compare(path string, o, n *Type) {
	if o.Kind != n.Kind {
		d.kindChanged(path, o, n)
		return
	}
	if !o.Nullable && n.Nullable && !d.request {
		d.add(Potential, "nullable-added", path, "value may now be null")
	}
	switch o.Kind {
	case KindNumber, KindString:
		if o.Format != n.Format {
			d.add(Potential, "format-changed", path, "%s format changed from %s to %s",
				o.Kind, formatName(o.Format), formatName(n.Format))
		}
	case KindArray:
		d.compare(path+"[]", o.Elem, n.Elem)
	case KindMap:
		d.compare(path+"{}", o.Elem, n.Elem)
	case KindOpaque:
		if o.GoType != n.GoType {
			d.add(Warning, "marshaler-changed", path,
				"custom MarshalJSON type changed from %s to %s; wire shape cannot be verified",
				o.GoType, n.GoType)
		}
	case KindObject:
		if o.Ref != "" && n.Ref != "" {
			pair := o.Ref + "\x00" + n.Ref
			if d.request {
				pair = "request\x00" + pair
			}
			if d.seen[pair] {
				return
			}
			d.seen[pair] = true
		}
		d.fields(path, d.old.resolve(o).Fields, d.new.resolve(n).Fields)
	}
}

func formatName(f string) string {
	if f == "" {
		return "(none)"
	}
	return f
}

func describe(t *Type) string {
	s := string(t.Kind)
	if t.Format != "" {
		s += "(" + t.Format + ")"
	}
	return s
}

func (d *differ) kindChanged(path string, o, n *Type) {
	switch {
	case n.Kind == KindOpaque:
		d.add(Warning, "marshaler-added", path,
			"%s now has a custom MarshalJSON; wire shape cannot be verified", n.GoType)
	case o.Kind == KindOpaque:
		d.add(Warning, "marshaler-removed", path,
			"custom MarshalJSON of %s removed; now encodes as %s", o.GoType, describe(n))
	case n.Kind == KindUnsupported:
		d.add(Breaking, "type-unsupported", path, "new type cannot be encoded by encoding/json")
	case o.Kind == KindAny || n.Kind == KindAny:
		d.add(Potential, "type-changed", path, "type changed from %s to %s", describe(o), describe(n))
	default:
		d.add(Breaking, "type-changed", path, "type changed from %s to %s", describe(o), describe(n))
	}
}

func (d *differ) fields(path string, of, nf []Field) {
	newByName := map[string]Field{}
	for _, f := range nf {
		newByName[f.Name] = f
	}
	oldNames := map[string]bool{}
	for _, f := range of {
		oldNames[f.Name] = true
	}
	matched := map[string]bool{}

	for _, f := range of {
		p := path + "." + f.Name
		g, ok := newByName[f.Name]
		if !ok {
			g, ok = caseMatch(f.Name, nf, oldNames, matched)
			switch {
			case !ok && d.request:
				d.add(Potential, "field-removed", p,
					"request field %q is no longer read; values clients send for it are silently ignored", f.Name)
				continue
			case !ok:
				d.add(Breaking, "field-removed", p, "field %q was removed", f.Name)
				continue
			case d.request:
				d.add(Info, "field-case-changed", p,
					"request key changed from %q to %q; encoding/json matches keys case-insensitively, so the old key still works",
					f.Name, g.Name)
			default:
				d.add(Breaking, "field-case-changed", p,
					"JSON key changed from %q to %q: encoding/json still decodes the old key, "+
						"but encoded output and case-sensitive clients see a different key",
					f.Name, g.Name)
			}
		}
		matched[g.Name] = true
		d.options(p, f, g)
		d.compare(p, f.Type, g.Type)
	}
	for _, g := range nf {
		if !matched[g.Name] {
			d.add(Info, "field-added", path+"."+g.Name, "field %q was added", g.Name)
		}
	}
}

// caseMatch finds a new field whose name differs from name only in case
// and that is not already accounted for.
func caseMatch(name string, nf []Field, oldNames, matched map[string]bool) (Field, bool) {
	for _, g := range nf {
		if !oldNames[g.Name] && !matched[g.Name] && strings.EqualFold(g.Name, name) {
			return g, true
		}
	}
	return Field{}, false
}

func (d *differ) options(path string, f, g Field) {
	switch {
	case !f.AsString && g.AsString:
		d.add(Breaking, "string-option-added", path, `",string" option added: value is now encoded as a quoted string`)
	case f.AsString && !g.AsString:
		d.add(Breaking, "string-option-removed", path, `",string" option removed: value is no longer a quoted string`)
	}
	if d.request {
		return // omitempty and omitzero only affect encoding
	}
	wasOmit, isOmit := f.OmitEmpty || f.OmitZero, g.OmitEmpty || g.OmitZero
	switch {
	case !wasOmit && isOmit:
		d.add(Potential, "omit-added", path, "field may now be omitted (%s)", omitName(g))
	case wasOmit && !isOmit:
		d.add(Info, "omit-removed", path, "field is now always present")
	}
}

func omitName(f Field) string {
	switch {
	case f.OmitEmpty && f.OmitZero:
		return "omitempty,omitzero"
	case f.OmitZero:
		return "omitzero"
	}
	return "omitempty"
}
