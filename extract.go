package wirecheck

import (
	"fmt"
	"go/token"
	"go/types"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"

	"golang.org/x/tools/go/packages"
)

// Config selects the code to extract a Schema from.
type Config struct {
	// Dir is the directory to load packages from (usually a module root).
	// Empty means the current directory.
	Dir string
	// Patterns are package patterns relative to Dir, such as "./api/...".
	// Empty means "./...".
	Patterns []string
	// Types restricts the roots to these types, written as "User",
	// "api.User" or "example.com/api.User". Empty means every exported,
	// non-generic struct type in the matched packages. Setting it also
	// turns off endpoint detection.
	Types []string
	// SkipEndpoints turns off HTTP endpoint detection.
	SkipEndpoints bool
}

// Extract loads the packages described by cfg and returns the JSON shape
// of their types.
func Extract(cfg Config) (*Schema, error) {
	patterns := cfg.Patterns
	if len(patterns) == 0 {
		patterns = []string{"./..."}
	}
	fset := token.NewFileSet()
	pkgs, err := packages.Load(&packages.Config{
		Mode: packages.NeedName | packages.NeedTypes | packages.NeedSyntax | packages.NeedTypesInfo,
		Dir:  cfg.Dir,
		Fset: fset,
	}, patterns...)
	if err != nil {
		return nil, fmt.Errorf("loading packages: %w", err)
	}
	if len(pkgs) == 0 {
		return nil, fmt.Errorf("no packages matched %v", patterns)
	}

	// A package with only type errors is still checked (a change to a
	// model often breaks code elsewhere) but marked incomplete. Packages
	// that cannot be parsed or listed are skipped.
	x := &extractor{schema: &Schema{Types: map[string]*Type{}}}
	var errs []string
	var usable []*packages.Package
	for _, p := range pkgs {
		if len(p.Errors) == 0 && p.Types != nil {
			usable = append(usable, p)
			continue
		}
		msg := "no type information"
		if len(p.Errors) > 0 {
			msg = firstError(p.Errors, cfg.Dir)
			errs = append(errs, msg)
		}
		if p.Types != nil && p.TypesInfo != nil && onlyTypeErrors(p.Errors) {
			usable = append(usable, p)
			setKey(&x.schema.Incomplete, p.PkgPath, msg)
			continue
		}
		setKey(&x.schema.Skipped, p.PkgPath, msg)
	}
	if len(usable) == 0 {
		return nil, fmt.Errorf("loading packages:\n  %s", strings.Join(errs, "\n  "))
	}

	found := map[string]bool{}
	for _, pkg := range usable {
		scope := pkg.Types.Scope()
		for _, name := range scope.Names() {
			obj, ok := scope.Lookup(name).(*types.TypeName)
			if !ok || !obj.Exported() || obj.IsAlias() {
				continue
			}
			named, ok := obj.Type().(*types.Named)
			if !ok || named.TypeParams().Len() > 0 {
				continue
			}
			if len(cfg.Types) > 0 {
				m := matchType(cfg.Types, pkg.PkgPath, pkg.Name, name)
				if m == "" {
					continue
				}
				found[m] = true
			} else if _, isStruct := named.Underlying().(*types.Struct); !isStruct {
				continue
			}
			x.root(named)
		}
	}
	for _, t := range cfg.Types {
		if !found[t] {
			return nil, fmt.Errorf("type %q not found in %v", t, patterns)
		}
	}
	sort.Strings(x.schema.Roots)
	if len(cfg.Types) == 0 && !cfg.SkipEndpoints {
		x.schema.Endpoints = x.findEndpoints(usable, fset, cfg.Dir)
	}
	return x.schema, nil
}

func onlyTypeErrors(errs []packages.Error) bool {
	for _, e := range errs {
		if e.Kind != packages.TypeError {
			return false
		}
	}
	return true
}

func setKey(m *map[string]string, k, v string) {
	if *m == nil {
		*m = map[string]string{}
	}
	(*m)[k] = v
}

// firstError returns a one-line description of the first error, preferring
// type-checker errors (which carry a position) over go list output, with
// file paths made relative to dir.
func firstError(errs []packages.Error, dir string) string {
	e := errs[0]
	for _, c := range errs {
		if c.Kind == packages.TypeError {
			e = c
			break
		}
	}
	msg := e.Error()
	for line := range strings.Lines(msg) {
		if line = strings.TrimSpace(line); line != "" && !strings.HasPrefix(line, "-: #") && !strings.HasPrefix(line, "#") {
			msg = line
			break
		}
	}
	if abs, err := filepath.Abs(dir); err == nil {
		msg = strings.TrimPrefix(msg, abs+string(filepath.Separator))
	}
	if n := len(errs); n > 1 {
		msg += fmt.Sprintf(" (and %d more)", n-1)
	}
	return msg
}

func matchType(want []string, pkgPath, pkgName, name string) string {
	for _, w := range want {
		if w == name || w == pkgName+"."+name || w == pkgPath+"."+name {
			return w
		}
	}
	return ""
}

type extractor struct {
	schema *Schema
}

func (x *extractor) root(named *types.Named) {
	key := typeKey(named)
	t := x.typeOf(named)
	if t.Ref == "" {
		x.schema.Types[key] = t
	}
	x.schema.Roots = append(x.schema.Roots, key)
}

// typeKey returns the qualified name of t. Types declared inside a function
// get a position suffix, since two functions may declare types of the same name.
func typeKey(t types.Type) string {
	key := types.TypeString(t, nil)
	if n, ok := t.(*types.Named); ok {
		if obj := n.Obj(); obj.Pkg() != nil && obj.Parent() != nil && obj.Parent() != obj.Pkg().Scope() {
			key += "#" + strconv.Itoa(int(obj.Pos()))
		}
	}
	return key
}

// wellKnown are standard library types whose JSON shape is known even
// though they implement custom marshalers.
var wellKnown = map[string]Type{
	"time.Time":                {Kind: KindString, Format: "date-time"},
	"encoding/json.RawMessage": {Kind: KindAny},
	// Since Go 1.27, json.RawMessage is built on jsontext.Value.
	"encoding/json/jsontext.Value": {Kind: KindAny},
	"encoding/json.Number":         {Kind: KindNumber},
	"math/big.Int":                 {Kind: KindNumber, Format: "int"},

	// MongoDB ObjectIDs marshal as a 24-character hex string.
	"go.mongodb.org/mongo-driver/bson/primitive.ObjectID": {Kind: KindString, Format: "objectid"},
	"go.mongodb.org/mongo-driver/v2/bson.ObjectID":        {Kind: KindString, Format: "objectid"},
}

func (x *extractor) typeOf(t types.Type) *Type {
	switch tt := t.(type) {
	case *types.Alias:
		if wk, ok := wellKnown[types.TypeString(tt, nil)]; ok {
			c := wk
			c.GoType = types.TypeString(tt, nil)
			return &c
		}
		return x.typeOf(types.Unalias(tt))

	case *types.Named:
		key := typeKey(tt)
		if wk, ok := wellKnown[key]; ok {
			c := wk
			c.GoType = key
			return &c
		}
		if hasMethod(tt, "MarshalJSON") {
			return &Type{Kind: KindOpaque, GoType: key}
		}
		if hasMethod(tt, "MarshalText") {
			return &Type{Kind: KindString, Format: "text", GoType: key}
		}
		if s, ok := tt.Underlying().(*types.Struct); ok {
			if _, done := x.schema.Types[key]; !done {
				def := &Type{Kind: KindObject, GoType: key}
				x.schema.Types[key] = def // register first: types may be recursive
				def.Fields = x.fields(s)
			}
			return &Type{Kind: KindObject, Ref: key, GoType: key}
		}
		c := *x.typeOf(tt.Underlying())
		c.GoType = key
		return &c

	case *types.Basic:
		return basic(tt)

	case *types.Pointer:
		c := *x.typeOf(tt.Elem())
		c.Nullable = true
		return &c

	case *types.Slice:
		if isByte(tt.Elem()) {
			return &Type{Kind: KindString, Format: "base64", Nullable: true}
		}
		return &Type{Kind: KindArray, Nullable: true, Elem: x.typeOf(tt.Elem())}

	case *types.Array:
		return &Type{Kind: KindArray, Elem: x.typeOf(tt.Elem())}

	case *types.Map:
		return &Type{Kind: KindMap, Nullable: true, Elem: x.typeOf(tt.Elem())}

	case *types.Struct:
		return &Type{Kind: KindObject, Fields: x.fields(tt)}

	case *types.Interface, *types.TypeParam:
		return &Type{Kind: KindAny}
	}
	return &Type{Kind: KindUnsupported}
}

func basic(b *types.Basic) *Type {
	info := b.Info()
	switch {
	case info&types.IsBoolean != 0:
		return &Type{Kind: KindBool}
	case info&types.IsInteger != 0:
		if info&types.IsUnsigned != 0 {
			return &Type{Kind: KindNumber, Format: "uint"}
		}
		return &Type{Kind: KindNumber, Format: "int"}
	case info&types.IsFloat != 0:
		return &Type{Kind: KindNumber, Format: "float"}
	case info&types.IsString != 0:
		return &Type{Kind: KindString}
	}
	return &Type{Kind: KindUnsupported}
}

// hasMethod reports whether t or *t has the named method.
func hasMethod(t types.Type, name string) bool {
	if _, isPtr := t.(*types.Pointer); !isPtr {
		t = types.NewPointer(t)
	}
	return types.NewMethodSet(t).Lookup(nil, name) != nil
}

// isByte reports whether a slice of t encodes as a base64 string.
func isByte(t types.Type) bool {
	t = types.Unalias(t)
	b, ok := t.Underlying().(*types.Basic)
	if !ok || b.Kind() != types.Uint8 {
		return false
	}
	if n, ok := t.(*types.Named); ok {
		return !hasMethod(n, "MarshalJSON") && !hasMethod(n, "MarshalText")
	}
	return true
}

type candidate struct {
	field  Field
	depth  int
	tagged bool
}

// fields returns the JSON members of s, following encoding/json's rules
// for tags, unexported fields and embedded-struct promotion.
func (x *extractor) fields(s *types.Struct) []Field {
	var cands []candidate
	x.collect(s, 0, map[string]bool{}, &cands)

	// Group by JSON name, keeping first-seen order.
	var order []string
	byName := map[string][]candidate{}
	for _, c := range cands {
		if _, ok := byName[c.field.Name]; !ok {
			order = append(order, c.field.Name)
		}
		byName[c.field.Name] = append(byName[c.field.Name], c)
	}
	var out []Field
	for _, name := range order {
		if f, ok := dominant(byName[name]); ok {
			out = append(out, f)
		}
	}
	return out
}

// dominant applies encoding/json's rule for fields that share a JSON name:
// the shallowest one wins; at equal depth a single tagged field wins;
// otherwise all of them are dropped.
func dominant(cs []candidate) (Field, bool) {
	minDepth := cs[0].depth
	for _, c := range cs {
		minDepth = min(minDepth, c.depth)
	}
	var top []candidate
	for _, c := range cs {
		if c.depth == minDepth {
			top = append(top, c)
		}
	}
	if len(top) == 1 {
		return top[0].field, true
	}
	var tagged []candidate
	for _, c := range top {
		if c.tagged {
			tagged = append(tagged, c)
		}
	}
	if len(tagged) == 1 {
		return tagged[0].field, true
	}
	return Field{}, false
}

func (x *extractor) collect(s *types.Struct, depth int, seen map[string]bool, out *[]candidate) {
	for i := 0; i < s.NumFields(); i++ {
		v := s.Field(i)
		tag := reflect.StructTag(s.Tag(i)).Get("json")
		if tag == "-" {
			continue
		}
		name, opts, _ := strings.Cut(tag, ",")

		if v.Embedded() {
			ft := types.Unalias(v.Type())
			if p, ok := ft.(*types.Pointer); ok {
				ft = types.Unalias(p.Elem())
			}
			st, isStruct := ft.Underlying().(*types.Struct)
			if !v.Exported() && !isStruct {
				continue
			}
			if name == "" && isStruct {
				key := typeKey(ft)
				if seen[key] {
					continue
				}
				seen[key] = true
				x.collect(st, depth+1, seen, out)
				delete(seen, key)
				continue
			}
		} else if !v.Exported() {
			continue
		}

		tagged := name != ""
		if name == "" {
			name = v.Name()
		}
		*out = append(*out, candidate{
			field: Field{
				Name:      name,
				GoName:    v.Name(),
				Type:      x.typeOf(v.Type()),
				OmitEmpty: hasOpt(opts, "omitempty"),
				OmitZero:  hasOpt(opts, "omitzero"),
				AsString:  hasOpt(opts, "string") && stringable(v.Type()),
			},
			depth:  depth,
			tagged: tagged,
		})
	}
}

func hasOpt(opts, want string) bool {
	for o := range strings.SplitSeq(opts, ",") {
		if o == want {
			return true
		}
	}
	return false
}

// stringable reports whether the ",string" option applies to t.
func stringable(t types.Type) bool {
	t = types.Unalias(t)
	if p, ok := t.(*types.Pointer); ok {
		t = p.Elem()
	}
	b, ok := t.Underlying().(*types.Basic)
	return ok && b.Info()&(types.IsBoolean|types.IsInteger|types.IsFloat|types.IsString) != 0
}
