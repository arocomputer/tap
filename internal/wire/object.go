// Package wire holds what tap needs at its JSON boundaries: objects that keep their key order,
// for files people edit by hand, and limits and metadata rules for MCP messages.
package wire

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
)

// Field is one named value in an Object.
type Field struct {
	Name  string
	Value any
}

// Object is a JSON object that keeps the order of its keys. Config files are read into it and
// written from it, so an edit moves nothing a person arranged.
type Object []Field

// Get returns a value, or nil when it is absent.
func (o Object) Get(name string) any {
	for _, f := range o {
		if f.Name == name {
			return f.Value
		}
	}
	return nil
}

// Has reports whether a key is present, including one that holds null.
func (o Object) Has(name string) bool {
	return slices.ContainsFunc(o, func(f Field) bool { return f.Name == name })
}

// Set replaces a value in place, or adds it at the end.
func (o *Object) Set(name string, value any) {
	for i := range *o {
		if (*o)[i].Name == name {
			(*o)[i].Value = value
			return
		}
	}
	*o = append(*o, Field{name, value})
}

// Delete removes a key.
func (o *Object) Delete(name string) {
	*o = slices.DeleteFunc(*o, func(f Field) bool { return f.Name == name })
}

// MarshalJSON writes the keys in their order.
func (o Object) MarshalJSON() ([]byte, error) {
	b := []byte{'{'}
	for i, f := range o {
		if i > 0 {
			b = append(b, ',')
		}
		name, err := JSON(f.Name)
		if err != nil {
			return nil, err
		}
		value, err := JSON(f.Value)
		if err != nil {
			return nil, err
		}
		b = append(append(append(b, name...), ':'), value...)
	}
	return append(b, '}'), nil
}

// JSON encodes a value on one line, leaving <, > and & as they are.
func JSON(value any) ([]byte, error) { return encode(value, "") }

// Pretty encodes a value for people to read, indented by two spaces.
func Pretty(value any) ([]byte, error) { return encode(value, "  ") }

func encode(value any, indent string) ([]byte, error) {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	e.SetIndent("", indent)
	if err := e.Encode(value); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(b.Bytes(), []byte("\n")), nil
}

// Decode parses JSON, giving objects as Object and numbers with their spelling kept. An error
// says where the JSON breaks and never quotes more than the character it breaks at, since what
// surrounds it may be a credential.
func Decode(data []byte) (any, error) {
	var whole json.RawMessage
	if err := json.Unmarshal(data, &whole); err != nil {
		if syntax, ok := err.(*json.SyntaxError); ok {
			before := data[:min(max(int(syntax.Offset)-1, 0), len(data))]
			line := bytes.Count(before, []byte("\n")) + 1
			return nil, fmt.Errorf("line %d, column %d: %w", line, len(before)-bytes.LastIndexByte(before, '\n'), err)
		}
		return nil, err
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	return decode(d)
}

func decode(d *json.Decoder) (any, error) {
	t, err := d.Token()
	if err != nil {
		return nil, err
	}
	switch t {
	case json.Delim('{'):
		o := Object{}
		for d.More() {
			key, err := d.Token()
			if err != nil {
				return nil, err
			}
			value, err := decode(d)
			if err != nil {
				return nil, err
			}
			o.Set(key.(string), value)
		}
		_, err = d.Token()
		return o, err
	case json.Delim('['):
		list := []any{}
		for d.More() {
			value, err := decode(d)
			if err != nil {
				return nil, err
			}
			list = append(list, value)
		}
		_, err = d.Token()
		return list, err
	}
	return t, nil
}
