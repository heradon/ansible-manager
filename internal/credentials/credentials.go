// Package credentials contains the schema and conversion helpers for
// credential types. Secrets themselves are only ever decrypted in the
// executor.
package credentials

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

type Field struct {
	Key      string `json:"key"`
	Label    string `json:"label"`
	Type     string `json:"type"` // text, password, textarea, number, checkbox
	Required bool   `json:"required"`
	Help     string `json:"help,omitempty"`
	// Purpose controls how the value is passed to Ansible. Built-in purposes
	// are interpreted by the executor. Custom types use env and extra_var.
	Purpose  string   `json:"purpose,omitempty"`
	EnvVar   string   `json:"env_var,omitempty"`
	ExtraVar string   `json:"extra_var,omitempty"`
	Default  string   `json:"default,omitempty"`
	Options  []string `json:"options,omitempty"`
}

type Type struct {
	ID          string  `json:"id"`
	Name        string  `json:"name"`
	Description string  `json:"description"`
	Fields      []Field `json:"fields"`
	Builtin     bool    `json:"builtin"`
	CreatedAt   string  `json:"created_at,omitempty"`
}

var keyRe = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)
var envRe = regexp.MustCompile(`^[A-Z][A-Z0-9_]{0,127}$`)

// ValidateType validates a custom credential type.
func ValidateType(t Type) error {
	if strings.TrimSpace(t.Name) == "" || len(t.Name) > 100 {
		return errors.New("credential type name is required (max 100 characters)")
	}
	if !regexp.MustCompile(`^[a-z][a-z0-9_]{1,63}$`).MatchString(t.ID) {
		return errors.New("credential type id must be lowercase letters, digits and underscores")
	}
	if len(t.Fields) == 0 || len(t.Fields) > 30 {
		return errors.New("a credential type needs 1-30 fields")
	}
	seen := map[string]bool{}
	hasSecret := false
	for i := range t.Fields {
		f := &t.Fields[i]
		if !keyRe.MatchString(f.Key) {
			return fmt.Errorf("invalid field key %q", f.Key)
		}
		if seen[f.Key] {
			return fmt.Errorf("duplicate field key %q", f.Key)
		}
		seen[f.Key] = true
		if strings.TrimSpace(f.Label) == "" {
			return fmt.Errorf("field %q has no label", f.Key)
		}
		switch f.Type {
		case "text", "password", "textarea", "number", "checkbox", "select":
		default:
			return fmt.Errorf("field %q has unsupported type %q", f.Key, f.Type)
		}
		if f.Type == "password" {
			hasSecret = true
		}
		if f.Purpose == "env" {
			if !envRe.MatchString(f.EnvVar) {
				return fmt.Errorf("field %q needs an uppercase environment variable name", f.Key)
			}
		}
		if f.Purpose == "extra_var" {
			if !keyRe.MatchString(f.ExtraVar) {
				return fmt.Errorf("field %q needs a valid extra variable name", f.Key)
			}
		}
		if f.Purpose != "" && f.Purpose != "env" && f.Purpose != "extra_var" {
			return fmt.Errorf("field %q has invalid purpose %q (allowed: env, extra_var)", f.Key, f.Purpose)
		}
	}
	if !hasSecret {
		return errors.New("a credential type must contain at least one password field")
	}
	return nil
}

// ParseFields decodes a type's JSON fields.
func ParseFields(raw string) ([]Field, error) {
	var fields []Field
	if err := json.Unmarshal([]byte(raw), &fields); err != nil {
		return nil, err
	}
	return fields, nil
}

// ValidatePayload checks required fields and drops unknown keys.
func ValidatePayload(fields []Field, payload map[string]any) (map[string]any, error) {
	out := map[string]any{}
	for _, f := range fields {
		v, exists := payload[f.Key]
		if !exists || v == nil || strings.TrimSpace(fmt.Sprint(v)) == "" {
			if f.Required {
				return nil, fmt.Errorf("field %q is required", f.Label)
			}
			continue
		}
		switch f.Type {
		case "checkbox":
			switch t := v.(type) {
			case bool:
				out[f.Key] = t
			case string:
				out[f.Key] = t == "true" || t == "on" || t == "1"
			default:
				return nil, fmt.Errorf("field %q must be a boolean", f.Label)
			}
		case "number":
			out[f.Key] = v
		default:
			s, ok := v.(string)
			if !ok {
				return nil, fmt.Errorf("field %q must be text", f.Label)
			}
			if len(s) > 1<<20 {
				return nil, fmt.Errorf("field %q is too large", f.Label)
			}
			out[f.Key] = s
		}
	}
	return out, nil
}

// Secrets returns all potentially sensitive values from a payload.
func Secrets(fields []Field, payload map[string]any) []string {
	var out []string
	for _, f := range fields {
		v, ok := payload[f.Key]
		if !ok {
			continue
		}
		s := fmt.Sprint(v)
		if s == "" {
			continue
		}
		if f.Type == "password" || f.Purpose == "ssh_key" || f.Purpose == "secret" || f.Purpose == "vault" || f.Purpose == "become" {
			out = append(out, s, strings.ReplaceAll(s, "\n", `\n`), strings.ReplaceAll(s, "\r\n", `\n`))
		}
	}
	return out
}
