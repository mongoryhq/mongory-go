package mongory

import (
	"bytes"
	"database/sql"
	"database/sql/driver"
	"encoding"
	"encoding/json"
	"fmt"
)

var (
	_ json.Unmarshaler         = (*Matcher)(nil)
	_ json.Marshaler           = (*Matcher)(nil)
	_ json.Marshaler           = Matcher{}
	_ encoding.TextUnmarshaler = (*Matcher)(nil)
	_ sql.Scanner              = (*Matcher)(nil)
	_ driver.Valuer            = (*Matcher)(nil)
	_ driver.Valuer            = Matcher{}
)

// UnmarshalJSON decodes a JSON condition document and compiles it into m.
// Following standard encoding/json conventions, JSON null resets m to the zero
// Matcher without error. Invalid JSON or invalid Mongory conditions return an
// error wrapping [ErrInvalidCondition].
func (m *Matcher) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if bytes.Equal(trimmed, []byte("null")) {
		*m = Matcher{}
		return nil
	}
	compiled, err := CompileJSON(trimmed)
	if err != nil {
		return err
	}
	*m = *compiled
	return nil
}

// MarshalJSON encodes the compiled matcher's source condition back into JSON.
// A zero Matcher marshals as JSON null.
func (m Matcher) MarshalJSON() ([]byte, error) {
	if m.tree == nil {
		return []byte("null"), nil
	}
	if len(m.rawJSON) > 0 {
		return bytes.Clone(m.rawJSON), nil
	}
	if m.source == nil {
		return []byte("{}"), nil
	}
	return json.Marshal(m.source)
}

// UnmarshalText decodes a UTF-8 JSON condition string into m, enabling direct
// integration with YAML, TOML, flag, and environment config decoders.
func (m *Matcher) UnmarshalText(text []byte) error {
	return m.UnmarshalJSON(text)
}

// Scan implements [sql.Scanner] for reading JSON / JSONB columns directly into
// a compiled Matcher. Accepts []byte, string, or nil.
func (m *Matcher) Scan(src any) error {
	switch v := src.(type) {
	case nil:
		*m = Matcher{}
		return nil
	case []byte:
		return m.UnmarshalJSON(v)
	case string:
		return m.UnmarshalJSON([]byte(v))
	default:
		return fmt.Errorf("%w: cannot scan %T into Matcher", ErrInvalidCondition, src)
	}
}

// Value implements [driver.Valuer] for writing a compiled Matcher back to a
// SQL JSON / JSONB / TEXT column. Returns nil for a zero Matcher.
func (m Matcher) Value() (driver.Value, error) {
	if m.tree == nil {
		return nil, nil
	}
	b, err := m.MarshalJSON()
	if err != nil {
		return nil, err
	}
	return string(b), nil
}
