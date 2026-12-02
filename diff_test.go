package wirecheck

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// load writes src as package api of a throwaway module and extracts it.
func load(t *testing.T, src string, typeNames ...string) *Schema {
	t.Helper()
	dir := t.TempDir()
	write(t, filepath.Join(dir, "go.mod"), "module example.com/api\n\ngo 1.22\n")
	write(t, filepath.Join(dir, "api.go"), "package api\n\n"+src)
	s, err := Extract(Config{Dir: dir, Patterns: []string{"."}, Types: typeNames})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestDiff(t *testing.T) {
	tests := []struct {
		name     string
		old, new string
		want     []string // "severity rule path"
	}{
		{
			name: "no change",
			old:  "type User struct { ID int `json:\"id\"` }",
			new:  "type User struct { ID int `json:\"id\"` }",
		},
		{
			name: "field removed",
			old:  "type User struct { ID int; Email string `json:\"email\"` }",
			new:  "type User struct { ID int }",
			want: []string{"breaking field-removed api.User.email"},
		},
		{
			name: "field hidden with dash tag",
			old:  "type User struct { Password string `json:\"password\"` }",
			new:  "type User struct { Password string `json:\"-\"` }",
			want: []string{"breaking field-removed api.User.password"},
		},
		{
			name: "field made unexported",
			old:  "type User struct { Name string }",
			new:  "type User struct { name string }",
			want: []string{"breaking field-removed api.User.Name"},
		},
		{
			name: "json name renamed",
			old:  "type User struct { Name string `json:\"user_name\"` }",
			new:  "type User struct { Name string `json:\"userName\"` }",
			want: []string{
				"breaking field-removed api.User.user_name",
				"info field-added api.User.userName",
			},
		},
		{
			name: "case-only rename",
			old:  "type User struct { UserID int `json:\"userId\"` }",
			new:  "type User struct { UserID int `json:\"userID\"` }",
			want: []string{"breaking field-case-changed api.User.userId"},
		},
		{
			name: "adding a tag that changes only case",
			old:  "type User struct { Name string }",
			new:  "type User struct { Name string `json:\"name\"` }",
			want: []string{"breaking field-case-changed api.User.Name"},
		},
		{
			name: "field added",
			old:  "type User struct { ID int }",
			new:  "type User struct { ID int; Email string }",
			want: []string{"info field-added api.User.Email"},
		},
		{
			name: "type changed",
			old:  "type User struct { ID int `json:\"id\"` }",
			new:  "type User struct { ID string `json:\"id\"` }",
			want: []string{"breaking type-changed api.User.id"},
		},
		{
			name: "int to float",
			old:  "type Item struct { Price int }",
			new:  "type Item struct { Price float64 }",
			want: []string{"potential format-changed api.Item.Price"},
		},
		{
			name: "int width change is not reported",
			old:  "type Item struct { Qty int32 }",
			new:  "type Item struct { Qty int64 }",
		},
		{
			name: "string to time",
			old:  "type Event struct { At string }",
			new:  "import \"time\"\n\ntype Event struct { At time.Time }",
			want: []string{"potential format-changed api.Event.At"},
		},
		{
			name: "string to []byte",
			old:  "type Blob struct { Data string }",
			new:  "type Blob struct { Data []byte }",
			want: []string{
				"potential format-changed api.Blob.Data",
				"potential nullable-added api.Blob.Data",
			},
		},
		{
			name: "omitempty added",
			old:  "type User struct { Email string `json:\"email\"` }",
			new:  "type User struct { Email string `json:\"email,omitempty\"` }",
			want: []string{"potential omit-added api.User.email"},
		},
		{
			name: "omitzero added",
			old:  "type User struct { Age int }",
			new:  "type User struct { Age int `json:\",omitzero\"` }",
			want: []string{"potential omit-added api.User.Age"},
		},
		{
			name: "omitempty removed",
			old:  "type User struct { Email string `json:\"email,omitempty\"` }",
			new:  "type User struct { Email string `json:\"email\"` }",
			want: []string{"info omit-removed api.User.email"},
		},
		{
			name: "string option added",
			old:  "type Account struct { Balance int64 `json:\"balance\"` }",
			new:  "type Account struct { Balance int64 `json:\"balance,string\"` }",
			want: []string{"breaking string-option-added api.Account.balance"},
		},
		{
			name: "string option on a non-scalar is ignored",
			old:  "type A struct { Tags []string }",
			new:  "type A struct { Tags []string `json:\",string\"` }",
		},
		{
			name: "value to pointer",
			old:  "type User struct { Age int }",
			new:  "type User struct { Age *int }",
			want: []string{"potential nullable-added api.User.Age"},
		},
		{
			name: "pointer to value is not reported",
			old:  "type User struct { Age *int }",
			new:  "type User struct { Age int }",
		},
		{
			name: "nested change reports full path",
			old: `type Order struct { Items []Item ` + "`json:\"items\"`" + ` }
type Item struct { Price int ` + "`json:\"price\"`" + ` }`,
			new: `type Order struct { Items []Item ` + "`json:\"items\"`" + ` }
type Item struct { Price string ` + "`json:\"price\"`" + ` }`,
			// Item is compared once and reported at the first path reaching it.
			want: []string{"breaking type-changed api.Item.price"},
		},
		{
			name: "map value change",
			old:  "type Prices struct { ByID map[string]int }",
			new:  "type Prices struct { ByID map[string]bool }",
			want: []string{"breaking type-changed api.Prices.ByID{}"},
		},
		{
			name: "fields moved into embedded struct",
			old:  "type User struct { ID int; Created string; Name string }",
			new:  "type Meta struct { ID int; Created string }\ntype User struct { Meta; Name string }",
			want: []string{"info type-added api.Meta"},
		},
		{
			name: "embedded name conflict drops both fields",
			old:  "type A struct { ID int }\ntype B struct { Name string }\ntype User struct { A; B }",
			new:  "type A struct { ID int }\ntype B struct { Name string; ID int }\ntype User struct { A; B }",
			want: []string{
				"breaking field-removed api.User.ID",
				"info field-added api.B.ID",
			},
		},
		{
			name: "tagged field wins a conflict",
			old:  "type A struct { ID int `json:\"ID\"` }\ntype B struct { ID string }\ntype User struct { A; B }",
			new:  "type A struct { ID int `json:\"ID\"` }\ntype B struct { ID string }\ntype User struct { A; B }",
		},
		{
			name: "shallower field wins a conflict",
			old:  "type Inner struct { ID string }\ntype User struct { Inner; ID int }",
			new:  "type Inner struct { ID string }\ntype User struct { Inner; ID int }",
		},
		{
			name: "go type renamed with same shape",
			old:  "type Order struct { Addr Address }\ntype Address struct { City string }",
			new:  "type Order struct { Addr Location }\ntype Location struct { City string }",
			want: []string{
				"breaking type-removed api.Address",
				"info type-added api.Location",
			},
		},
		{
			name: "root type removed",
			old:  "type User struct{}\ntype Gone struct{}",
			new:  "type User struct{}",
			want: []string{"breaking type-removed api.Gone"},
		},
		{
			name: "custom marshaler added",
			old:  "type Money struct { Cents int }\ntype Order struct { Total Money }",
			new: "type Money struct { Cents int }\n" +
				"func (m Money) MarshalJSON() ([]byte, error) { return nil, nil }\n" +
				"type Order struct { Total Money }",
			want: []string{
				"warning marshaler-added api.Money",
				"warning marshaler-added api.Order.Total",
			},
		},
		{
			name: "text marshaler becomes string",
			old:  "type Level struct { N int }\ntype Cfg struct { L Level }",
			new: "type Level struct { N int }\n" +
				"func (l *Level) MarshalText() ([]byte, error) { return nil, nil }\n" +
				"type Cfg struct { L Level }",
			want: []string{
				"breaking type-changed api.Cfg.L",
				"breaking type-changed api.Level",
			},
		},
		{
			name: "interface to concrete",
			old:  "type Msg struct { Data any }",
			new:  "type Msg struct { Data map[string]string }",
			want: []string{"potential type-changed api.Msg.Data"},
		},
		{
			name: "recursive type",
			old:  "type Node struct { Children []*Node; Name string }",
			new:  "type Node struct { Children []*Node; Label string }",
			want: []string{
				"breaking field-removed api.Node.Name",
				"info field-added api.Node.Label",
			},
		},
		{
			name: "generic instantiation",
			old:  "type Page[T any] struct { Items []T }\ntype User struct{ ID int }\ntype Resp struct { Users Page[User] }",
			new:  "type Page[T any] struct { Items []T }\ntype User struct{ ID string }\ntype Resp struct { Users Page[User] }",
			want: []string{"breaking type-changed api.Resp.Users.Items[].ID"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			changes := Diff(load(t, tt.old), load(t, tt.new))
			var got []string
			for _, c := range changes {
				got = append(got, c.Severity.String()+" "+c.Rule+" "+c.Path)
			}
			slices.Sort(got)
			want := slices.Clone(tt.want)
			slices.Sort(want)
			if !slices.Equal(got, want) {
				t.Errorf("changes mismatch\n got: %q\nwant: %q", got, want)
				for _, c := range changes {
					t.Logf("  %v", c)
				}
			}
		})
	}
}

func TestTypeFilter(t *testing.T) {
	old := load(t, "type User struct{ ID int }\ntype Other struct{ X int }", "api.User")
	cur := load(t, "type User struct{ ID int }", "User")
	if got := Diff(old, cur); len(got) != 0 {
		t.Errorf("unexpected changes: %v", got)
	}
	if !slices.Equal(old.Roots, []string{"example.com/api.User"}) {
		t.Errorf("roots = %v", old.Roots)
	}
}

func TestTypeFilterNotFound(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "go.mod"), "module example.com/api\n\ngo 1.22\n")
	write(t, filepath.Join(dir, "api.go"), "package api\n\ntype User struct{}")
	if _, err := Extract(Config{Dir: dir, Types: []string{"Missing"}}); err == nil {
		t.Fatal("expected error for unknown type")
	}
}

func TestExtractShapes(t *testing.T) {
	s := load(t, `import (
	"encoding/json"
	"time"
)

type All struct {
	B    bool
	U    uint8
	F    float32
	Raw  json.RawMessage
	At   *time.Time
	Bin  []byte
	Arr  [2]byte
	M    map[string][]int
	Ch   chan int
	skip int
}`)
	got := map[string]string{}
	for _, f := range s.Types["example.com/api.All"].Fields {
		got[f.Name] = describeFull(f.Type)
	}
	want := map[string]string{
		"B":   "bool",
		"U":   "number(uint)",
		"F":   "number(float)",
		"Raw": "any",
		"At":  "string(date-time)?",
		"Bin": "string(base64)?",
		"Arr": "array<number(uint)>",
		"M":   "map<array<number(int)>?>?",
		"Ch":  "unsupported",
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("field %s = %q, want %q", k, got[k], v)
		}
	}
	if len(got) != len(want) {
		t.Errorf("fields = %v", got)
	}
}

// TestBrokenPackageSkipped checks that a package that stops compiling is
// reported as a warning, while the packages that still compile are checked.
func TestBrokenPackageSkipped(t *testing.T) {
	mk := func(modelField, repoBody string) *Schema {
		dir := t.TempDir()
		write(t, filepath.Join(dir, "go.mod"), "module example.com/svc\n\ngo 1.22\n")
		for _, sub := range []string{"models", "repo"} {
			if err := os.MkdirAll(filepath.Join(dir, sub), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		write(t, filepath.Join(dir, "models", "m.go"), "package models\n\ntype URL struct { "+modelField+" }\n")
		write(t, filepath.Join(dir, "repo", "r.go"), "package repo\n\nimport \"example.com/svc/models\"\n\n"+
			"type Row struct{ N int }\n\nfunc Code(u models.URL) string { "+repoBody+" }\n")
		s, err := Extract(Config{Dir: dir})
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	old := mk("Code string", "return u.Code")
	cur := mk("Code int", "return u.Code") // repo no longer compiles

	var got []string
	for _, c := range Diff(old, cur) {
		got = append(got, c.Severity.String()+" "+c.Rule+" "+c.Path)
	}
	want := []string{
		"breaking type-changed models.URL.Code",
		"warning package-not-checked example.com/svc/repo",
	}
	if !slices.Equal(got, want) {
		t.Errorf("got %q\nwant %q", got, want)
	}
}

// TestMongoObjectID uses a stand-in for the MongoDB driver (wired in with a
// replace directive) so the test runs offline.
func TestMongoObjectID(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "go.mod"), "module example.com/api\n\ngo 1.22\n\n"+
		"require go.mongodb.org/mongo-driver v1.0.0\n\nreplace go.mongodb.org/mongo-driver => ./mongo\n")
	write(t, filepath.Join(dir, "api.go"), "package api\n\n"+
		"import \"go.mongodb.org/mongo-driver/bson/primitive\"\n\n"+
		"type URL struct { ID primitive.ObjectID `json:\"id\"` }\n")
	if err := os.MkdirAll(filepath.Join(dir, "mongo", "bson", "primitive"), 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, "mongo", "go.mod"), "module go.mongodb.org/mongo-driver\n\ngo 1.22\n")
	write(t, filepath.Join(dir, "mongo", "bson", "primitive", "objectid.go"), "package primitive\n\n"+
		"type ObjectID [12]byte\n\n"+
		"func (id ObjectID) MarshalJSON() ([]byte, error) { return nil, nil }\n")

	s, err := Extract(Config{Dir: dir, Patterns: []string{"."}})
	if err != nil {
		t.Fatal(err)
	}
	got := describeFull(s.Types["example.com/api.URL"].Fields[0].Type)
	if got != "string(objectid)" {
		t.Errorf("ObjectID = %q, want string(objectid)", got)
	}
}

func describeFull(t *Type) string {
	s := describe(t)
	if t.Elem != nil {
		s += "<" + describeFull(t.Elem) + ">"
	}
	if t.Nullable {
		s += "?"
	}
	return s
}
