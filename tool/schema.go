package tool

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"unicode/utf8"
)

// ValidateArgs valida os argumentos contra o JSON Schema (subconjunto
// documentado em Spec.Schema). Schema vazio aceita qualquer objeto JSON.
func ValidateArgs(schema, args json.RawMessage) error {
	var v any
	if len(args) == 0 {
		args = json.RawMessage(`{}`)
	}
	if err := json.Unmarshal(args, &v); err != nil {
		return fmt.Errorf("argumentos não são JSON válido: %w", err)
	}
	if len(schema) == 0 {
		if _, ok := v.(map[string]any); !ok {
			return fmt.Errorf("argumentos devem ser um objeto")
		}
		return nil
	}
	var s map[string]any
	if err := json.Unmarshal(schema, &s); err != nil {
		return fmt.Errorf("schema inválido: %w", err)
	}
	return check("argumentos", s, v)
}

func check(path string, s map[string]any, v any) error {
	if enum, ok := s["enum"].([]any); ok {
		found := false
		for _, e := range enum {
			if e == v {
				found = true
			}
		}
		if !found {
			return fmt.Errorf("%s: valor fora das opções permitidas", path)
		}
	}
	typ, _ := s["type"].(string)
	switch typ {
	case "":
	case "object":
		m, ok := v.(map[string]any)
		if !ok {
			return fmt.Errorf("%s: esperado objeto", path)
		}
		props, _ := s["properties"].(map[string]any)
		if req, ok := s["required"].([]any); ok {
			for _, r := range req {
				name, _ := r.(string)
				if _, present := m[name]; !present {
					return fmt.Errorf("%s: campo obrigatório %q ausente", path, name)
				}
			}
		}
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			ps, known := props[k].(map[string]any)
			if !known {
				if ap, ok := s["additionalProperties"].(bool); ok && !ap {
					return fmt.Errorf("%s: campo %q não permitido", path, k)
				}
				continue
			}
			if err := check(path+"."+k, ps, m[k]); err != nil {
				return err
			}
		}
	case "string":
		str, ok := v.(string)
		if !ok {
			return fmt.Errorf("%s: esperado texto", path)
		}
		if n, ok := s["minLength"].(float64); ok && float64(utf8.RuneCountInString(str)) < n {
			return fmt.Errorf("%s: texto curto demais", path)
		}
	case "number", "integer":
		n, ok := v.(float64)
		if !ok {
			return fmt.Errorf("%s: esperado número", path)
		}
		if typ == "integer" && n != math.Trunc(n) {
			return fmt.Errorf("%s: esperado inteiro", path)
		}
		if mn, ok := s["minimum"].(float64); ok && n < mn {
			return fmt.Errorf("%s: abaixo do mínimo", path)
		}
		if mx, ok := s["maximum"].(float64); ok && n > mx {
			return fmt.Errorf("%s: acima do máximo", path)
		}
	case "boolean":
		if _, ok := v.(bool); !ok {
			return fmt.Errorf("%s: esperado booleano", path)
		}
	case "array":
		arr, ok := v.([]any)
		if !ok {
			return fmt.Errorf("%s: esperado lista", path)
		}
		if items, ok := s["items"].(map[string]any); ok {
			for i, it := range arr {
				if err := check(fmt.Sprintf("%s[%d]", path, i), items, it); err != nil {
					return err
				}
			}
		}
	default:
		return fmt.Errorf("%s: tipo de schema %q não suportado", path, typ)
	}
	return nil
}
