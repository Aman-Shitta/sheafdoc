package extract

import (
	"bytes"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"
	"unicode"
)

// Drafting a schema from a plain description. The model fills a small flat
// shape that it can manage reliably; code turns that into JSON Schema.

var scalars = []string{"string", "number", "integer", "boolean"}

// DraftShape constrains the model's reply. It is literal JSON because the model
// writes properties in the order listed here, and Go maps would sort them,
// asking for a field's columns before its name.
var DraftShape = json.RawMessage(`{"type":"object","additionalProperties":false,"required":["fields"],"properties":{
 "fields":{"type":"array","minItems":1,"maxItems":25,"items":{"type":"object","additionalProperties":false,
  "required":["name","type","description","columns"],"properties":{
   "name":{"type":"string"},
   "type":{"type":"string","enum":["string","number","integer","boolean","list","object_list"]},
   "description":{"type":"string"},
   "columns":{"type":"array","maxItems":12,"items":{"type":"object","additionalProperties":false,"required":["name","type"],"properties":{
     "name":{"type":"string"},"type":{"type":"string","enum":["string","number","integer","boolean"]}}}}}}}}}`)

// DraftPrompt asks for the fields a person described. It is deliberately short:
// longer rules and worked examples made Chandra group single values into lists.
func DraftPrompt(request string) string {
	return "Design the list of fields to extract from a document, based on the user's request.\n" +
		"Names are short snake_case. Use object_list for repeating rows that have several columns and give those columns; use list for repeating single values. columns is empty for every other type.\n" +
		"Only include what the user asked for.\n\nRequest: " + request
}

type draftField struct {
	Name        string       `json:"name"`
	Type        string       `json:"type"`
	Description string       `json:"description"`
	Columns     []draftField `json:"columns"`
}

// ordered keeps fields in the order they were asked for.
type ordered []struct {
	key   string
	value any
}

func (o ordered) MarshalJSON() ([]byte, error) {
	var b bytes.Buffer
	b.WriteByte('{')
	for i, p := range o {
		if i > 0 {
			b.WriteByte(',')
		}
		k, err := json.Marshal(p.key)
		if err != nil {
			return nil, err
		}
		v, err := json.Marshal(p.value)
		if err != nil {
			return nil, err
		}
		b.Write(k)
		b.WriteByte(':')
		b.Write(v)
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}

func snake(s string) string {
	return strings.Join(strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}), "_")
}

var numeric = regexp.MustCompile(`(^|_)(amount|total|subtotal|price|quantity|qty|balance|tax|cost|discount|pay|fee|salary)$`)

func scalar(name, kind string) string {
	if !slices.Contains(scalars, kind) {
		kind = "string"
	}
	if kind == "string" && numeric.MatchString(name) {
		return "number"
	}
	return kind
}

func properties(fields []draftField) (props ordered, names []string) {
	for _, f := range fields {
		name := snake(f.Name)
		if name == "" || slices.Contains(names, name) {
			continue
		}
		columns := f.Columns
		// A single column repeating the field's own name is just that value.
		if len(columns) == 1 && snake(columns[0].Name) == name {
			if f.Type != "list" && f.Type != "object_list" || numeric.MatchString(name) {
				f.Type = columns[0].Type
			}
			columns = nil
		}
		var def ordered
		add := func(k string, v any) {
			def = append(def, struct {
				key   string
				value any
			}{k, v})
		}
		inner, innerNames := properties(columns)
		switch {
		case len(inner) > 0: // columns mean rows, whatever the model called it
			add("type", "array")
			add("items", map[string]any{"type": "object", "properties": inner, "required": innerNames})
		case f.Type == "list" || f.Type == "object_list":
			add("type", "array")
			add("items", map[string]any{"type": "string"})
		default:
			add("type", scalar(name, f.Type))
		}
		if d := strings.TrimSpace(f.Description); d != "" {
			add("description", d)
		}
		props = append(props, struct {
			key   string
			value any
		}{name, def})
		names = append(names, name)
	}
	return
}

// FromDraft turns the model's reply into a JSON Schema.
func FromDraft(reply string) (string, error) {
	var d struct {
		Fields []draftField `json:"fields"`
	}
	if err := json.Unmarshal([]byte(reply), &d); err != nil {
		return "", errors.New("the model did not return a field list")
	}
	props, names := properties(d.Fields)
	if len(props) == 0 {
		return "", errors.New("no fields were found in that description")
	}
	out, err := json.MarshalIndent(struct {
		Type       string   `json:"type"`
		Properties ordered  `json:"properties"`
		Required   []string `json:"required"`
	}{"object", props, names}, "", "  ")
	if err != nil {
		return "", err
	}
	_, err = ParseSchema(string(out))
	return string(out), err
}
