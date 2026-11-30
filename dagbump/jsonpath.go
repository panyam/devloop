package dagbump

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

// setJSONString replaces the string at a dotted key path (meta.version) in
// a JSON document. It splices the new value into the original bytes, so key
// order and formatting stay as they were. It fails when the key is missing
// or its value is not a string.
func setJSONString(data []byte, key, val string) ([]byte, error) {
	path := strings.Split(key, ".")
	dec := json.NewDecoder(bytes.NewReader(data))
	start, end, err := findJSONString(dec, data, nil, path)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", key, err)
	}
	if start < 0 {
		return nil, fmt.Errorf("%s: no key %s", key, key)
	}
	quoted, _ := json.Marshal(val)
	out := append([]byte{}, data[:start]...)
	out = append(out, quoted...)
	return append(out, data[end:]...), nil
}

// readJSONString returns the string at a dotted key path.
func readJSONString(data []byte, key string) (string, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	start, end, err := findJSONString(dec, data, nil, strings.Split(key, "."))
	if err != nil {
		return "", fmt.Errorf("%s: %w", key, err)
	}
	if start < 0 {
		return "", fmt.Errorf("%s: no key %s", key, key)
	}
	var s string
	err = json.Unmarshal(data[start:end], &s)
	return s, err
}

// findJSONString reads one value from dec, at key path at, and returns the
// byte span of the string at path inside it, or -1 when path is not there.
func findJSONString(dec *json.Decoder, data []byte, at, path []string) (int, int, error) {
	tok, err := dec.Token()
	if err != nil {
		if err == io.EOF {
			err = errors.New("unexpected end of JSON")
		}
		return -1, -1, err
	}
	d, ok := tok.(json.Delim)
	if !ok {
		return -1, -1, nil
	}
	found, fend := -1, -1
	for dec.More() {
		if d != '{' {
			if _, _, err := findJSONString(dec, data, nil, nil); err != nil {
				return -1, -1, err
			}
			continue
		}
		ktok, err := dec.Token()
		if err != nil {
			return -1, -1, err
		}
		k, _ := ktok.(string)
		here := append(append([]string{}, at...), k)
		switch {
		case found < 0 && equalPath(here, path):
			afterKey := int(dec.InputOffset())
			vtok, err := dec.Token()
			if err != nil {
				return -1, -1, err
			}
			if vd, ok := vtok.(json.Delim); ok && (vd == '{' || vd == '[') {
				return -1, -1, errors.New("value is not a string")
			}
			if _, ok := vtok.(string); !ok {
				return -1, -1, errors.New("value is not a string")
			}
			found = afterKey + bytes.IndexByte(data[afterKey:], '"')
			fend = int(dec.InputOffset())
		case found < 0 && len(here) < len(path) && equalPath(here, path[:len(here)]):
			s, e, err := findJSONString(dec, data, here, path)
			if err != nil {
				return -1, -1, err
			}
			found, fend = s, e
		default:
			if _, _, err := findJSONString(dec, data, nil, nil); err != nil {
				return -1, -1, err
			}
		}
	}
	if _, err := dec.Token(); err != nil {
		return -1, -1, err
	}
	return found, fend, nil
}

func equalPath(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
