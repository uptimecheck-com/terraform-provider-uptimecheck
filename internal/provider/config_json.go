package provider

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
)

// decode reads JSON keeping numbers as written (10000 stays 10000, not 1e+04).
func decode(raw []byte) (any, error) {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var v any
	if err := d.Decode(&v); err != nil {
		return nil, err
	}
	return v, nil
}

// managedConfig is the server's monitor config limited to the keys the user wrote, at every depth, as
// compact JSON with sorted keys (what jsonencode() produces). The server fills in defaults for every key
// the user leaves out; tracking only the user's keys keeps those from showing up as drift, while
// a changed value for a key the user manages still does. `last` is the config the server answered
// when the user's was saved (see written.go), or empty when that isn't known.
func managedConfig(user string, server, last json.RawMessage) (string, error) {
	if user == "" {
		return "", nil
	}
	u, err := decode([]byte(user))
	if err != nil {
		return "", fmt.Errorf("config is not valid JSON: %w", err)
	}
	keys, ok := u.(map[string]any)
	if !ok {
		return "", fmt.Errorf("config must be a JSON object, like jsonencode({ expectedStatus = \"200\" })")
	}
	s, err := decodeObject(server)
	if err != nil {
		return "", err
	}
	l, err := decodeObject(last)
	if err != nil {
		return "", err
	}
	if _, known := l["headers"]; !known {
		if v, ok := s["headers"]; ok {
			s["headers"] = keepSecretHeaders(keys["headers"], v)
		}
	}
	b, err := json.Marshal(managed(keys, s, l))
	return string(b), err
}

// decodeObject reads a JSON object; anything else is an empty one.
func decodeObject(raw json.RawMessage) (map[string]any, error) {
	if len(raw) == 0 {
		return map[string]any{}, nil
	}
	v, err := decode(raw)
	if err != nil {
		return nil, err
	}
	if m, ok := v.(map[string]any); ok {
		return m, nil
	}
	return map[string]any{}, nil
}

// managed is managedConfig for one value.
func managed(user, server, last any) any {
	switch s := server.(type) {
	case map[string]any:
		u, ok := user.(map[string]any)
		if !ok {
			return server
		}
		l, _ := last.(map[string]any)
		out := map[string]any{}
		for k := range u {
			// A key the server dropped (unknown) stays out, so the plan shows the difference.
			if v, ok := s[k]; ok {
				out[k] = managed(u[k], v, l[k])
			}
		}
		return out
	case []any:
		u, ok := user.([]any)
		if !ok {
			return server
		}
		l, _ := last.([]any)
		out := make([]any, len(s))
		for i, v := range s {
			switch {
			case i >= len(u):
				out[i] = v
			case i < len(l):
				out[i] = managed(u[i], v, l[i])
			default:
				out[i] = managed(u[i], v, nil)
			}
		}
		return out
	case string:
		// Only texts are rewritten (trimmed, completed addresses, masked secrets).
		if _, ok := user.(string); ok && last == server {
			return user
		}
	}
	return server
}

// keepSecretHeaders puts the user's own values back into secret headers, which the API never returns
// (`value: ""` with `saved: true`), so a saved secret isn't seen as drift. Needed only while the
// server's last answer isn't known (state from before 0.2.2). Without a value of the
// user's for that name the masked entry stays, and the plan shows the difference.
func keepSecretHeaders(user, server any) any {
	us, ok1 := user.([]any)
	ss, ok2 := server.([]any)
	if !ok1 || !ok2 {
		return server
	}
	mine := map[string]any{}
	for _, u := range us {
		if h, ok := u.(map[string]any); ok {
			if name, ok := h["name"].(string); ok {
				mine[strings.ToLower(name)] = h["value"]
			}
		}
	}
	out := make([]any, len(ss))
	for i, e := range ss {
		h, ok := e.(map[string]any)
		if !ok {
			out[i] = e
			continue
		}
		name, _ := h["name"].(string)
		value, own := mine[strings.ToLower(name)]
		if saved, _ := h["saved"].(bool); saved && own {
			out[i] = map[string]any{"name": name, "value": value}
			continue
		}
		out[i] = h
	}
	return out
}
