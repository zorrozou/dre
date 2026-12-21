package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"unicode/utf8"
)

// encoding/json otherwise accepts repeated object names and case aliases.
// An authorization manifest must have one unambiguous value for each field.
func uniqueFields(b []byte) error {
	if !utf8.Valid(b) {
		return errors.New("invalid UTF-8 JSON input")
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	var visit func(int) error
	visit = func(depth int) error {
		if depth > 64 {
			return errors.New("JSON nesting exceeds limit")
		}
		tok, e := d.Token()
		if e != nil {
			return e
		}
		if depth == 0 && tok != json.Delim('{') {
			return errors.New("expected JSON object")
		}
		delim, ok := tok.(json.Delim)
		if !ok {
			return nil
		}
		switch delim {
		case '{', '[':
			seen := map[string]bool{}
			for d.More() {
				if delim == '{' {
					key, e := d.Token()
					if e != nil {
						return e
					}
					k, ok := key.(string)
					if !ok || k == "" || k != strings.ToLower(k) || seen[k] {
						return errors.New("expected unique lower-case JSON fields")
					}
					seen[k] = true
				}
				if e := visit(depth + 1); e != nil {
					return e
				}
			}
			_, e = d.Token()
			return e
		default:
			return errors.New("invalid JSON delimiter")
		}
	}
	return visit(0)
}
