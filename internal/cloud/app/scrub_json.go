package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"regexp"
	"strings"
)

var scrubSecretKeyNameRe = regexp.MustCompile(`(?i)^` + scrubSecretKey + `$`)

// scrubJSONDocument scrubs s structurally when, apart from surrounding
// whitespace, it is exactly one JSON object or array: the value of every
// secret-named key (other than null or a boolean) becomes "[REDACTED]",
// every other string and every key passes ScrubText unescaped, and the
// document is re-encoded compactly with its key order kept, so scrubbing can
// never break its syntax. ok is false for anything else.
func scrubJSONDocument(s string) (string, bool) {
	body := strings.TrimSpace(s)
	if body == "" || (body[0] != '{' && body[0] != '[') {
		return "", false
	}
	dec := json.NewDecoder(strings.NewReader(body))
	dec.UseNumber()
	var b bytes.Buffer
	if err := scrubJSONValue(dec, &b); err != nil {
		return "", false
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return "", false
	}
	lead := s[:len(s)-len(strings.TrimLeft(s, scrubSpace))]
	trail := s[len(strings.TrimRight(s, scrubSpace)):]
	return lead + b.String() + trail, true
}

func scrubJSONValue(dec *json.Decoder, b *bytes.Buffer) error {
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	switch v := tok.(type) {
	case json.Delim:
		closer := json.Delim('}')
		if v == '[' {
			closer = ']'
		}
		b.WriteByte(byte(v))
		for i := 0; dec.More(); i++ {
			if i > 0 {
				b.WriteByte(',')
			}
			if v == '[' {
				if err := scrubJSONValue(dec, b); err != nil {
					return err
				}
				continue
			}
			keyTok, err := dec.Token()
			if err != nil {
				return err
			}
			key, ok := keyTok.(string)
			if !ok {
				return errors.New("json: object key is not a string")
			}
			writeJSONString(b, ScrubText(key))
			b.WriteByte(':')
			if scrubSecretKeyNameRe.MatchString(key) {
				var raw json.RawMessage
				if err := dec.Decode(&raw); err != nil {
					return err
				}
				if t := string(bytes.TrimSpace(raw)); t == "null" || t == "true" || t == "false" {
					b.WriteString(t)
				} else {
					writeJSONString(b, redactedMarker)
				}
				continue
			}
			if err := scrubJSONValue(dec, b); err != nil {
				return err
			}
		}
		end, err := dec.Token()
		if err != nil || end != closer {
			return errors.New("json: unbalanced document")
		}
		b.WriteByte(byte(closer))
	case string:
		writeJSONString(b, ScrubText(v))
	case json.Number:
		b.WriteString(v.String())
	case bool:
		if v {
			b.WriteString("true")
		} else {
			b.WriteString("false")
		}
	case nil:
		b.WriteString("null")
	}
	return nil
}

func writeJSONString(b *bytes.Buffer, s string) {
	enc := json.NewEncoder(b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(s)
	b.Truncate(b.Len() - 1)
}
