package wirecheck

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// webPkg is a tiny stand-in for echo or gin, so tests run offline.
const webPkg = `package web

type Context struct{}

func (c *Context) JSON(code int, v any) error { return nil }
func (c *Context) Bind(v any) error          { return nil }

type Router struct{}

func (r *Router) GET(path string, h func(*Context) error)  {}
func (r *Router) POST(path string, h func(*Context) error) {}
`

// loadApp writes a module with package web and package app (src) and
// extracts it.
func loadApp(t *testing.T, src string) *Schema {
	t.Helper()
	dir := t.TempDir()
	write(t, filepath.Join(dir, "go.mod"), "module example.com/svc\n\ngo 1.22\n")
	for _, sub := range []string{"web", "app"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write(t, filepath.Join(dir, "web", "web.go"), webPkg)
	write(t, filepath.Join(dir, "app", "app.go"), src)
	s, err := Extract(Config{Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestEndpointDiff(t *testing.T) {
	const header = "package app\n\nimport (\n\t\"encoding/json\"\n\t\"net/http\"\n\n\t\"example.com/svc/web\"\n)\n\nvar _ = json.Marshal\nvar _ = http.StatusOK\nvar _ web.Context\n\n"
	tests := []struct {
		name     string
		old, new string
		want     []string
	}{
		{
			name: "map literal key renamed",
			old:  `func Routes(r *web.Router) { r.GET("/health", func(c *web.Context) error { return c.JSON(200, map[string]string{"status": "ok"}) }) }`,
			new:  `func Routes(r *web.Router) { r.GET("/health", func(c *web.Context) error { return c.JSON(200, map[string]string{"state": "ok"}) }) }`,
			want: []string{
				"breaking field-removed GET /health [200].status",
				"info field-added GET /health [200].state",
			},
		},
		{
			name: "map value type changed through a local variable",
			old: `func Routes(r *web.Router) { r.GET("/n", func(c *web.Context) error {
	resp := map[string]any{"count": 1}
	return c.JSON(http.StatusOK, resp)
}) }`,
			new: `func Routes(r *web.Router) { r.GET("/n", func(c *web.Context) error {
	resp := map[string]any{"count": "1"}
	return c.JSON(http.StatusOK, resp)
}) }`,
			want: []string{"breaking type-changed GET /n [200].count"},
		},
		{
			name: "map returned by a method",
			old: `type URL struct{ Code string }
func (u URL) Stats() map[string]any { return map[string]any{"code": u.Code} }
func Routes(r *web.Router) { r.GET("/s", func(c *web.Context) error { return c.JSON(200, URL{}.Stats()) }) }`,
			new: `type URL struct{ Code int }
func (u URL) Stats() map[string]any { return map[string]any{"code": u.Code} }
func Routes(r *web.Router) { r.GET("/s", func(c *web.Context) error { return c.JSON(200, URL{}.Stats()) }) }`,
			want: []string{
				"breaking type-changed GET /s [200].code",
				"breaking type-changed app.URL.Code",
			},
		},
		{
			name: "struct response reported under the endpoint",
			old: `type User struct{ ID int ` + "`json:\"id\"`" + ` }
func get(c *web.Context) error { return c.JSON(200, User{}) }
func Routes(r *web.Router) { r.GET("/users/:id", get) }`,
			new: `type User struct{ ID string ` + "`json:\"id\"`" + ` }
func get(c *web.Context) error { return c.JSON(200, User{}) }
func Routes(r *web.Router) { r.GET("/users/:id", get) }`,
			want: []string{"breaking type-changed GET /users/:id [200].id"},
		},
		{
			name: "request struct declared in the handler",
			old: `func Routes(r *web.Router) { r.POST("/shorten", func(c *web.Context) error {
	var in struct {
		URL  string ` + "`json:\"url\"`" + `
		Code string ` + "`json:\"code\"`" + `
		Tag  string ` + "`json:\"tag\"`" + `
	}
	return c.Bind(&in)
}) }`,
			new: `func Routes(r *web.Router) { r.POST("/shorten", func(c *web.Context) error {
	var in struct {
		URL  int    ` + "`json:\"url\"`" + `
		Code string ` + "`json:\"CODE\"`" + `
		Note string ` + "`json:\"note,omitempty\"`" + `
	}
	return c.Bind(&in)
}) }`,
			want: []string{
				"breaking type-changed POST /shorten [request].url",
				"info field-added POST /shorten [request].note",
				"info field-case-changed POST /shorten [request].code",
				"potential field-removed POST /shorten [request].tag",
			},
		},
		{
			name: "status code changed",
			old:  `func Routes(r *web.Router) { r.POST("/x", func(c *web.Context) error { return c.JSON(200, map[string]int{"id": 1}) }) }`,
			new:  `func Routes(r *web.Router) { r.POST("/x", func(c *web.Context) error { return c.JSON(http.StatusCreated, map[string]int{"id": 1}) }) }`,
			want: []string{
				"potential status-removed POST /x [200]",
				"info status-added POST /x [201]",
			},
		},
		{
			name: "endpoint removed and added",
			old:  `func Routes(r *web.Router) { r.GET("/old", func(c *web.Context) error { return nil }) }`,
			new:  `func Routes(r *web.Router) { r.GET("/new", func(c *web.Context) error { return nil }) }`,
			want: []string{
				"breaking endpoint-removed GET /old",
				"info endpoint-added GET /new",
			},
		},
		{
			name: "net/http with WriteHeader and Encode",
			old: `func Routes(mux *http.ServeMux) {
	mux.HandleFunc("POST /items", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusCreated)
		json.NewEncoder(w).Encode(map[string]any{"id": 1})
	})
}`,
			new: `func Routes(mux *http.ServeMux) {
	mux.HandleFunc("POST /items", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusCreated)
		json.NewEncoder(w).Encode(map[string]any{"id": 1.5})
	})
}`,
			want: []string{"potential format-changed POST /items [201].id"},
		},
		{
			name: "helper function writing the response",
			old: `func writeJSON(w http.ResponseWriter, status int, v any) {
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}
func Routes(mux *http.ServeMux) {
	mux.HandleFunc("/ping", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, map[string]bool{"ok": true}) })
}`,
			new: `func writeJSON(w http.ResponseWriter, status int, v any) {
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}
func Routes(mux *http.ServeMux) {
	mux.HandleFunc("/ping", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, map[string]string{"ok": "yes"}) })
}`,
			want: []string{"breaking type-changed ANY /ping [200].ok"},
		},
		{
			name: "non-route Get calls are ignored",
			old:  `type Cache struct{}; func (Cache) Get(k string, f func()) {}; func F() { Cache{}.Get("key", func() {}) }`,
			new:  `type Cache struct{}; func (Cache) Get(k string, f func()) {}; func F() {}`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			changes := Diff(loadApp(t, header+tt.old), loadApp(t, header+tt.new))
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
