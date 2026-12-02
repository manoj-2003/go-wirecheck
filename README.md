# go-wirecheck

[![Go Reference](https://pkg.go.dev/badge/github.com/manoj-2003/go-wirecheck.svg)](https://pkg.go.dev/github.com/manoj-2003/go-wirecheck)
[![CI](https://github.com/manoj-2003/go-wirecheck/actions/workflows/ci.yml/badge.svg)](https://github.com/manoj-2003/go-wirecheck/actions/workflows/ci.yml)

**Catch breaking JSON changes in your Go structs before you deploy.**

In many Go services the structs *are* the API contract. Renaming a field,
changing its type or adding `omitempty` compiles fine, passes your tests and
still breaks every client that reads that JSON. `wirecheck` compares two
versions of your code and reports how the `encoding/json` output changed.

```console
$ wirecheck diff -base origin/main ./api/...
BREAKING   api.Order.id      type-changed        type changed from number(int) to string
BREAKING   api.User.userId   field-case-changed  JSON key changed from "userId" to "userID": ...
POTENTIAL  api.Order.coupon  omit-added          field may now be omitted (omitempty)
INFO       api.Order.notes   field-added         field "notes" was added

2 breaking, 1 potentially breaking, 0 warnings, 1 info
```

## Install

Requires Go 1.26 or newer.

```sh
go install github.com/manoj-2003/go-wirecheck/cmd/wirecheck@latest
```

## Usage

```sh
wirecheck diff ./...                      # working tree vs HEAD (before you commit)
wirecheck diff -base origin/main ./...    # branch vs main (in CI)
wirecheck diff -base v1.4.0 ./api/...     # vs a release tag
wirecheck diff -old ../old-checkout .     # vs another directory
wirecheck diff -type User,Order ./api     # only these types and what they contain
wirecheck schema ./api                    # print the extracted JSON schema
```

| Flag | Default | Meaning |
|---|---|---|
| `-base` | `HEAD` | Git revision holding the old version |
| `-old` | | Directory holding the old version (instead of `-base`) |
| `-dir` | `.` | Directory holding the new version |
| `-type` | all exported structs | Root types to check (repeatable or comma-separated) |
| `-format` | `text` | `text` or `json` |
| `-endpoints` | `true` | Detect HTTP endpoints and check their request and response bodies |
| `-color` | `auto` | `auto` (only in a terminal, off when `NO_COLOR` is set), `always` or `never` |
| `-fail-on` | `breaking` | Exit 1 at this severity or above: `breaking`, `potential`, `warning`, `info`, `never` |

Exit status: `0` no change at or above `-fail-on`, `1` such a change was found,
`2` error.

### GitHub Actions

```yaml
- uses: actions/checkout@v5
  with:
    fetch-depth: 0          # wirecheck needs the base revision
- uses: actions/setup-go@v6
  with:
    go-version: stable
- run: go install github.com/manoj-2003/go-wirecheck/cmd/wirecheck@latest
- run: wirecheck diff -base origin/${{ github.base_ref }} ./...
```

## HTTP endpoints

Many handlers never declare a response type: they write
`c.JSON(200, map[string]any{"short_url": u})` or return a map built by a
helper. wirecheck finds your routes and reads the JSON each handler reads and
writes, including map literals, so these changes are caught too:

```console
$ wirecheck diff
BREAKING   GET /stats/:shortCode [200].short_code  type-changed     type changed from string to number(int)
BREAKING   GET /health [200].status                field-removed    field "status" was removed
POTENTIAL  POST /shorten [request].custom_code     field-removed    request field "custom_code" is no longer read; ...
POTENTIAL  POST /shorten [200]                     status-removed   no longer responds with status 200
```

| Detected | Examples |
|---|---|
| Routes | `e.GET("/users/:id", h)` (echo, gin), `r.Get(...)` (chi, fiber), `mux.HandleFunc("POST /items", h)` (net/http) |
| Responses | `c.JSON(status, v)`, `c.IndentedJSON`, fiber's `c.Status(201).JSON(v)`, `json.NewEncoder(w).Encode(v)` after `w.WriteHeader(status)` |
| Helpers | functions such as `writeJSON(w, status, v)` that pass a parameter to one of the above |
| Requests | `c.Bind(&v)`, `c.ShouldBindJSON(&v)`, `c.BodyParser(&v)`, `json.NewDecoder(r.Body).Decode(&v)` |
| Bodies | structs (including ones declared inside the handler), map literals with constant keys (inline, in a local variable, or returned by a function) |

Requests are checked from the server's side. A removed request field is only
*potentially* breaking (clients' values are silently ignored), case changes
are harmless (decoding is case-insensitive), and `omitempty` does not matter.

Routes are matched by method and path. Paths registered on router groups
(`api := e.Group("/api")`) are recorded without the group prefix.

## Rules

| Rule | Severity | Example |
|---|---|---|
| `field-removed` | breaking | field deleted, unexported, or tagged `json:"-"` |
| `field-case-changed` | breaking | `json:"userId"` → `json:"userID"` |
| `type-changed` | breaking | `int` → `string`, struct → array |
| `string-option-added` / `-removed` | breaking | `json:"balance"` → `json:"balance,string"` |
| `type-removed` | breaking | a checked root type no longer exists |
| `type-unsupported` | breaking | field becomes a `chan` or `func` |
| `omit-added` | potential | `omitempty` or `omitzero` added |
| `nullable-added` | potential | `int` → `*int`, value → slice or map |
| `format-changed` | potential | `int` → `float64`, `string` → `time.Time` or `[]byte` |
| `type-changed` (to/from `any`) | potential | `any` → `map[string]string` |
| `marshaler-added` / `-removed` / `-changed` | warning | type gains a custom `MarshalJSON` |
| `endpoint-removed` | breaking | a route is no longer registered |
| `status-removed`, `request-body-removed` / `-added` | potential | handler no longer responds with 200, or stops reading its body |
| `package-not-checked` | warning | a package cannot be loaded in one version; the rest are still checked |
| `package-has-errors` | warning | a package has compile errors; it is checked, but results may be partial |
| `endpoint-added`, `status-added` | info | |
| `field-added`, `omit-removed`, `type-added` | info | |

A rename shows up as `field-removed` plus `field-added`.

**Why is a case-only rename breaking?** `encoding/json` matches keys
case-insensitively when *decoding*, so Go clients still read the old key. But
the *encoded* output now has a different key, and JavaScript, Python and most
other clients compare keys exactly.

## What it understands

wirecheck reads your code with `go/types` and follows the `encoding/json` rules:

- JSON names from tags, `json:"-"`, unexported fields
- `omitempty`, `omitzero` and `,string`, which is only counted where encoding/json applies it
- Fields promoted from embedded structs, including the rules for which field wins when two share a name (shallowest wins, then the one with a tag, otherwise both are dropped)
- Pointers, slices and maps as nullable; `[]byte` as a base64 string
- `time.Time`, `json.RawMessage`, `json.Number`, `big.Int`, and MongoDB `ObjectID` (driver v1 and v2)
- `encoding.TextMarshaler` as a string; custom `MarshalJSON` as unknown (reported as a warning)
- Generic types, through their instantiations
- Recursive types

The comparison is **structural**. Renaming a Go type, or moving fields into an
embedded struct, is not reported when the JSON output stays the same. A changed
type that is used in several places is reported once, at the first path that
reaches it.

## Use as a library

```go
old, err := wirecheck.Extract(wirecheck.Config{Dir: oldDir, Patterns: []string{"./api/..."}})
if err != nil { ... }
cur, err := wirecheck.Extract(wirecheck.Config{Dir: ".", Patterns: []string{"./api/..."}})
if err != nil { ... }

for _, c := range wirecheck.Diff(old, cur) {
	fmt.Println(c.Severity, c.Rule, c.Path, c.Message)
}
```

## Limitations

- Checks the JSON **shape**, not the values. A change in meaning with the same shape (a price changing from rupees to paise, a date switching time zones) is not detected; use snapshot or contract tests for that.
- Follows `encoding/json` (v1). `encoding/json/v2` has different defaults, such as case-sensitive matching.
- Request bodies get request-specific severities only when found through an endpoint. A plain struct type is checked as a response.
- Cannot see inside custom `MarshalJSON` / `UnmarshalJSON` implementations.
- Map key types are not compared.

## Contributing

Issues and pull requests are welcome. Each rule has a case in
[`diff_test.go`](diff_test.go): an old source, a new source and the changes
expected. To add or change a rule, start by adding a case.

```sh
go test ./...
```

## License

[MIT](LICENSE)
