// Package wirecheck detects potentially breaking changes in the JSON wire
// format of Go types between two versions of the same code.
//
// It loads Go packages, works out how encoding/json would serialize each
// exported struct (field names, tag options, embedded-field promotion,
// pointers, custom marshalers), and compares the resulting shapes.
//
// Typical use:
//
//	old, err := wirecheck.Extract(wirecheck.Config{Dir: oldDir, Patterns: []string{"./api/..."}})
//	// handle err
//	cur, err := wirecheck.Extract(wirecheck.Config{Dir: ".", Patterns: []string{"./api/..."}})
//	// handle err
//	for _, c := range wirecheck.Diff(old, cur) {
//		fmt.Println(c)
//	}
//
// The comparison is structural: renaming a Go type or moving fields into an
// embedded struct is not reported when the JSON output stays the same.
//
// wirecheck follows encoding/json (v1) semantics.
package wirecheck

import "strings"

// Kind is the JSON shape of a value.
type Kind string

// The JSON kinds a Go type can serialize to.
const (
	KindObject Kind = "object"
	KindArray  Kind = "array"
	KindMap    Kind = "map"
	KindString Kind = "string"
	KindNumber Kind = "number"
	KindBool   Kind = "bool"
	// KindAny is an interface, json.RawMessage, or a type parameter: any JSON value.
	KindAny Kind = "any"
	// KindOpaque is a type with a custom MarshalJSON method, whose output
	// cannot be determined statically.
	KindOpaque Kind = "opaque"
	// KindUnsupported is a type encoding/json cannot encode (chan, func, complex).
	KindUnsupported Kind = "unsupported"
)

// Type describes the JSON shape of a Go type.
type Type struct {
	Kind Kind `json:"kind"`
	// Format refines Kind: "int", "uint" or "float" for numbers;
	// "base64", "date-time", "objectid" or "text" (encoding.TextMarshaler)
	// for strings.
	Format string `json:"format,omitempty"`
	// Nullable reports whether the value can encode as null
	// (pointers, slices and maps).
	Nullable bool `json:"nullable,omitempty"`
	// Ref is set for named struct types: the key of the definition in Schema.Types.
	Ref string `json:"ref,omitempty"`
	// GoType is the qualified Go type name, for named types.
	GoType string `json:"goType,omitempty"`
	// Elem is the element type of an array or the value type of a map.
	Elem *Type `json:"elem,omitempty"`
	// Fields holds the fields of an object definition, in encoding order.
	Fields []Field `json:"fields,omitempty"`
}

// Field is one JSON object member, after encoding/json's tag and
// embedding rules have been applied.
type Field struct {
	// Name is the JSON key.
	Name string `json:"name"`
	// GoName is the Go struct field name.
	GoName string `json:"goName"`
	Type   *Type  `json:"type"`
	// OmitEmpty and OmitZero mirror the omitempty and omitzero tag options.
	OmitEmpty bool `json:"omitempty,omitempty"`
	OmitZero  bool `json:"omitzero,omitempty"`
	// AsString mirrors the ",string" tag option (only set where it takes effect).
	AsString bool `json:"string,omitempty"`
}

// Schema is the JSON shape of a set of Go types.
type Schema struct {
	// Roots lists the keys of the types that were selected for checking, sorted.
	Roots []string `json:"roots"`
	// Types maps qualified Go type names (such as "example.com/api.User")
	// to their definitions. It holds every root plus every named struct
	// reachable from one.
	Types map[string]*Type `json:"types"`
	// Skipped maps the import paths of packages that could not be loaded
	// (usually because they do not compile) to the first error. Their
	// types are not part of the schema.
	Skipped map[string]string `json:"skipped,omitempty"`
	// Incomplete maps the import paths of packages that have type errors
	// to the first error. They are still checked, but results may be partial.
	Incomplete map[string]string `json:"incomplete,omitempty"`
	// Endpoints maps routes such as "GET /users/:id" to the JSON they read
	// and write.
	Endpoints map[string]*Endpoint `json:"endpoints,omitempty"`
}

// pkgOf returns the import path of a root key such as "example.com/api.User".
func pkgOf(key string) string {
	if i := strings.LastIndexByte(key, '.'); i >= 0 {
		return key[:i]
	}
	return key
}

// resolve returns the object definition t refers to, keeping t's nullability.
func (s *Schema) resolve(t *Type) *Type {
	if t.Kind != KindObject || t.Ref == "" {
		return t
	}
	def, ok := s.Types[t.Ref]
	if !ok {
		return t
	}
	c := *def
	c.Nullable = t.Nullable
	return &c
}
