// Package extract validates user schemas and checks extracted values against the page text.
package extract

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"paperlane/internal/layout"
)

type noRemote struct{}

func (noRemote) Load(url string) (any, error) {
	return nil, errors.New("external $ref is not allowed")
}

func compile(schema map[string]any) (*jsonschema.Schema, error) {
	c := jsonschema.NewCompiler()
	c.UseLoader(noRemote{})
	if err := c.AddResource("mem:///schema.json", schema); err != nil {
		return nil, err
	}
	return c.Compile("mem:///schema.json")
}

// ParseSchema accepts a JSON Schema describing an object.
func ParseSchema(raw string) (map[string]any, error) {
	if len(raw) > 64<<10 {
		return nil, errors.New("page_schema is larger than 64KB")
	}
	var s map[string]any
	if err := json.Unmarshal([]byte(raw), &s); err != nil {
		return nil, errors.New("page_schema is not valid JSON")
	}
	props, _ := s["properties"].(map[string]any)
	if len(props) == 0 {
		return nil, errors.New(`page_schema needs a "properties" object`)
	}
	if _, ok := s["type"]; !ok {
		s["type"] = "object"
	}
	if s["type"] != "object" {
		return nil, errors.New(`page_schema "type" must be "object"`)
	}
	if _, err := compile(s); err != nil {
		return nil, fmt.Errorf("invalid page_schema: %w", err)
	}
	return s, nil
}

// Validate checks the model's reply against the schema.
func Validate(schema map[string]any, reply string) (any, error) {
	sch, err := compile(schema)
	if err != nil {
		return nil, err
	}
	v, err := jsonschema.UnmarshalJSON(strings.NewReader(reply))
	if err != nil {
		return nil, errors.New("model reply was not valid JSON")
	}
	if err := sch.Validate(v); err != nil {
		return nil, fmt.Errorf("model reply did not match the schema: %w", err)
	}
	return v, nil
}

func norm(s string) string {
	return " " + strings.Join(strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}), " ") + " "
}

// Matches printed numbers, including thousands separators: 1,234.50
var printed = regexp.MustCompile(`-?\d{1,3}(?:,\d{3})+(?:\.\d+)?|-?\d+(?:\.\d+)?`)

// hasNumber compares by value, so 16.5 matches a printed 16.50.
func hasNumber(text string, want float64) bool {
	for _, m := range printed.FindAllString(text, -1) {
		if v, err := strconv.ParseFloat(strings.ReplaceAll(m, ",", ""), 64); err == nil && v == want {
			return true
		}
	}
	return false
}

var (
	numberToken = regexp.MustCompile(`\d[\d.,]*\d|\d`)
	dotGrouped  = regexp.MustCompile(`^\d{1,3}(?:\.\d{3})+$`)
	dotDecimal  = regexp.MustCompile(`^\d[\d,]*\.\d{1,2}$`)
)

// PlainThousands rewrites 63.000 as 63000 in text that groups thousands with dots,
// as Indonesian or German receipts do. It leaves text alone unless dot grouping is
// clearly the convention: several such numbers and hardly any dot decimals.
func PlainThousands(text string) string {
	grouped, decimals := 0, 0
	for _, t := range numberToken.FindAllString(text, -1) {
		switch {
		case dotGrouped.MatchString(t):
			grouped++
		case dotDecimal.MatchString(t):
			decimals++
		}
	}
	if grouped < 2 || decimals*3 > grouped {
		return text
	}
	return numberToken.ReplaceAllStringFunc(text, func(t string) string {
		if dotGrouped.MatchString(t) {
			return strings.ReplaceAll(t, ".", "")
		}
		return t
	})
}

type Citations struct {
	Fields     map[string][]string `json:"fields"`     // field path -> block ids containing the value
	Unverified []string            `json:"unverified"` // values not found verbatim in the text
}

// Cite finds which blocks contain each extracted string or number.
func Cite(value any, blocks []layout.Block) Citations {
	texts, raw := make([]string, len(blocks)), make([]string, len(blocks))
	for i, b := range blocks {
		raw[i] = layout.Text(b)
		texts[i] = norm(raw[i])
	}
	// Numbers are compared the way extraction saw them.
	const sep = "\x00"
	numeric := strings.Split(PlainThousands(strings.Join(raw, sep)), sep)
	out := Citations{Fields: map[string][]string{}, Unverified: []string{}}
	var walk func(path string, v any)
	walk = func(path string, v any) {
		s := ""
		var number *float64
		switch x := v.(type) {
		case map[string]any:
			for k, c := range x {
				walk(strings.TrimPrefix(path+"."+k, "."), c)
			}
			return
		case []any:
			for i, c := range x {
				walk(path+"["+strconv.Itoa(i)+"]", c)
			}
			return
		case string:
			s = x
		case json.Number:
			s = x.String()
			if f, err := x.Float64(); err == nil {
				number = &f
			}
		default:
			return // booleans and nulls have no verbatim form
		}
		want := norm(s)
		if strings.TrimSpace(want) == "" {
			return
		}
		for i, t := range texts {
			if number != nil && hasNumber(numeric[i], *number) || number == nil && strings.Contains(t, want) {
				out.Fields[path] = append(out.Fields[path], blocks[i].ID)
			}
		}
		if len(out.Fields[path]) == 0 {
			out.Unverified = append(out.Unverified, path)
		}
	}
	walk("", value)
	return out
}
