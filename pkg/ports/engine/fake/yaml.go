package fake

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

type yamlLine struct {
	num           int // 1-based line number
	indent        int
	hasLeadingTab bool
	raw           string
	text          string // trimmed left/right after stripping comments
	blank         bool
}

// unmarshalYAML parses a YAML document (using Go stdlib only) into dst via JSON struct tags.
func unmarshalYAML(data []byte, dst any) error {
	val, err := parseYAML(string(data))
	if err != nil {
		return err
	}
	if val == nil {
		return nil
	}
	raw, err := json.Marshal(val)
	if err != nil {
		return fmt.Errorf("yaml: encode intermediate json: %w", err)
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		return fmt.Errorf("yaml: decode into %T: %w", dst, err)
	}
	return nil
}

func parseYAML(src string) (any, error) {
	src = strings.ReplaceAll(src, "\r\n", "\n")
	src = strings.ReplaceAll(src, "\r", "\n")
	if src != "" {
		src = strings.TrimSuffix(src, "\n")
	}
	rawLines := strings.Split(src, "\n")

	lines := make([]yamlLine, len(rawLines))
	for i, rl := range rawLines {
		indent := 0
		for indent < len(rl) && rl[indent] == ' ' {
			indent++
		}
		hasLeadingTab := indent < len(rl) && rl[indent] == '\t'
		trimmed := strings.TrimSpace(rl[indent:])
		if trimmed == "" || strings.HasPrefix(trimmed, "#") || (indent == 0 && (trimmed == "---" || trimmed == "...")) {
			lines[i] = yamlLine{num: i + 1, indent: indent, hasLeadingTab: hasLeadingTab, raw: rl, blank: true}
			continue
		}
		cleaned := stripYAMLComment(trimmed)
		lines[i] = yamlLine{
			num:           i + 1,
			indent:        indent,
			hasLeadingTab: hasLeadingTab,
			raw:           rl,
			text:          strings.TrimSpace(cleaned),
			blank:         strings.TrimSpace(cleaned) == "",
		}
	}

	p := &yamlParser{lines: lines}
	p.skipBlanks()
	if p.eof() {
		return nil, nil
	}
	val, err := p.parseNode(p.cur().indent)
	if err != nil {
		return nil, err
	}
	p.skipBlanks()
	if !p.eof() {
		if p.cur().hasLeadingTab {
			return nil, fmt.Errorf("yaml line %d: tabs are not allowed for indentation", p.cur().num)
		}
		return nil, fmt.Errorf("yaml line %d: unexpected trailing content %q", p.cur().num, p.cur().text)
	}
	return val, nil
}

type yamlParser struct {
	lines []yamlLine
	pos   int
}

func (p *yamlParser) eof() bool {
	return p.pos >= len(p.lines)
}

func (p *yamlParser) cur() yamlLine {
	return p.lines[p.pos]
}

func (p *yamlParser) skipBlanks() {
	for p.pos < len(p.lines) && p.lines[p.pos].blank {
		p.pos++
	}
}

func (p *yamlParser) parseNode(expectedIndent int) (any, error) {
	p.skipBlanks()
	if p.eof() {
		return nil, nil
	}
	line := p.cur()
	if line.hasLeadingTab {
		return nil, fmt.Errorf("yaml line %d: tabs are not allowed for indentation", line.num)
	}
	if line.indent < expectedIndent {
		return nil, nil
	}
	if isSeqItem(line.text) {
		return p.parseSequence(line.indent)
	}
	if _, _, ok := splitMappingLine(line.text); ok {
		return p.parseMapping(line.indent)
	}
	p.pos++
	return parseFlowOrScalar(line.text, line.num)
}

func isSeqItem(text string) bool {
	return text == "-" || strings.HasPrefix(text, "- ")
}

func (p *yamlParser) parseSequence(seqIndent int) ([]any, error) {
	var out []any
	for {
		p.skipBlanks()
		if p.eof() {
			break
		}
		line := p.cur()
		if line.hasLeadingTab {
			return nil, fmt.Errorf("yaml line %d: tabs are not allowed for indentation", line.num)
		}
		if line.indent < seqIndent {
			break
		}
		if line.indent > seqIndent {
			return nil, fmt.Errorf("yaml line %d: unexpected indentation %d in sequence at %d", line.num, line.indent, seqIndent)
		}
		if !isSeqItem(line.text) {
			break
		}

		// Compute column offset of the content following "-".
		rest := ""
		itemIndent := seqIndent + 2
		if len(line.text) > 1 {
			afterDash := line.text[1:]
			spaces := 0
			for spaces < len(afterDash) && afterDash[spaces] == ' ' {
				spaces++
			}
			itemIndent = seqIndent + 1 + spaces
			rest = strings.TrimSpace(afterDash)
		}
		p.pos++

		if rest == "" {
			p.skipBlanks()
			if p.eof() || p.cur().indent <= seqIndent {
				out = append(out, nil)
				continue
			}
			item, err := p.parseNode(p.cur().indent)
			if err != nil {
				return nil, err
			}
			out = append(out, item)
			continue
		}

		if style, chomp, ok := parseBlockScalarHeader(rest); ok {
			s, err := p.parseBlockScalar(seqIndent, style, chomp)
			if err != nil {
				return nil, err
			}
			out = append(out, s)
			continue
		}

		if key, valPart, ok := splitMappingLine(rest); ok {
			m, err := p.parseInlineMapping(itemIndent, line.num, key, valPart)
			if err != nil {
				return nil, err
			}
			out = append(out, m)
			continue
		}

		v, err := parseFlowOrScalar(rest, line.num)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

func (p *yamlParser) parseInlineMapping(mapIndent int, firstLineNum int, firstKey, firstVal string) (map[string]any, error) {
	m := make(map[string]any)
	val, err := p.parseMappingValue(mapIndent, firstLineNum, firstVal)
	if err != nil {
		return nil, err
	}
	m[firstKey] = val

	if err := p.parseMappingEntries(m, mapIndent); err != nil {
		return nil, err
	}
	return m, nil
}

func (p *yamlParser) parseMapping(mapIndent int) (map[string]any, error) {
	m := make(map[string]any)
	if err := p.parseMappingEntries(m, mapIndent); err != nil {
		return nil, err
	}
	return m, nil
}

func (p *yamlParser) parseMappingEntries(m map[string]any, mapIndent int) error {
	for {
		p.skipBlanks()
		if p.eof() {
			break
		}
		line := p.cur()
		if line.hasLeadingTab {
			return fmt.Errorf("yaml line %d: tabs are not allowed for indentation", line.num)
		}
		if line.indent < mapIndent {
			break
		}
		if line.indent > mapIndent {
			return fmt.Errorf("yaml line %d: unexpected indentation %d in mapping at %d", line.num, line.indent, mapIndent)
		}
		if isSeqItem(line.text) {
			break
		}
		key, valPart, ok := splitMappingLine(line.text)
		if !ok {
			return fmt.Errorf("yaml line %d: expected mapping entry, got %q", line.num, line.text)
		}
		p.pos++
		val, err := p.parseMappingValue(mapIndent, line.num, valPart)
		if err != nil {
			return err
		}
		m[key] = val
	}
	return nil
}

func (p *yamlParser) parseMappingValue(mapIndent int, lineNum int, valPart string) (any, error) {
	if valPart == "" {
		p.skipBlanks()
		if p.eof() {
			return nil, nil
		}
		next := p.cur()
		if next.indent > mapIndent || (next.indent == mapIndent && isSeqItem(next.text)) {
			return p.parseNode(next.indent)
		}
		return nil, nil
	}
	if style, chomp, ok := parseBlockScalarHeader(valPart); ok {
		return p.parseBlockScalar(mapIndent, style, chomp)
	}
	return parseFlowOrScalar(valPart, lineNum)
}

func parseBlockScalarHeader(s string) (style byte, chomp byte, ok bool) {
	if len(s) == 0 || (s[0] != '|' && s[0] != '>') {
		return 0, 0, false
	}
	style = s[0]
	rest := s[1:]
	if len(rest) == 0 {
		return style, 0, true
	}
	if len(rest) == 1 && (rest[0] == '-' || rest[0] == '+') {
		return style, rest[0], true
	}
	return 0, 0, false
}

func (p *yamlParser) parseBlockScalar(parentIndent int, style byte, chomp byte) (string, error) {
	var collected []string
	blockIndent := -1

	for p.pos < len(p.lines) {
		raw := p.lines[p.pos].raw
		spaceIndent := 0
		for spaceIndent < len(raw) && raw[spaceIndent] == ' ' {
			spaceIndent++
		}
		// Only empty or spaces-only lines are blank lines; lines containing tabs after block
		// indentation carry literal tab content and must not be stripped by strings.TrimSpace.
		if spaceIndent == len(raw) {
			if blockIndent != -1 && spaceIndent > blockIndent {
				collected = append(collected, raw[blockIndent:])
			} else {
				collected = append(collected, "")
			}
			p.pos++
			continue
		}
		if spaceIndent <= parentIndent {
			break
		}
		if blockIndent == -1 {
			blockIndent = spaceIndent
		}
		if spaceIndent < blockIndent {
			break
		}
		collected = append(collected, raw[blockIndent:])
		p.pos++
	}

	trailingBlanks := 0
	for len(collected) > 0 && collected[len(collected)-1] == "" {
		collected = collected[:len(collected)-1]
		trailingBlanks++
	}

	var body string
	if style == '>' {
		var b strings.Builder
		for i, line := range collected {
			if i > 0 {
				if line == "" || collected[i-1] == "" {
					b.WriteByte('\n')
				} else {
					b.WriteByte(' ')
				}
			}
			b.WriteString(line)
		}
		body = b.String()
	} else {
		body = strings.Join(collected, "\n")
	}

	switch chomp {
	case '-':
		return body, nil
	case '+':
		var suffix strings.Builder
		if len(collected) > 0 {
			suffix.WriteByte('\n')
		}
		for i := 0; i < trailingBlanks; i++ {
			suffix.WriteByte('\n')
		}
		return body + suffix.String(), nil
	default:
		if len(collected) == 0 {
			return "", nil
		}
		return body + "\n", nil
	}
}

func stripYAMLComment(s string) string {
	var inSingle, inDouble, escaped bool
	for i := 0; i < len(s); i++ {
		c := s[i]
		if escaped {
			escaped = false
			continue
		}
		if inDouble {
			if c == '\\' {
				escaped = true
			} else if c == '"' {
				inDouble = false
			}
			continue
		}
		if inSingle {
			if c == '\'' {
				if i+1 < len(s) && s[i+1] == '\'' {
					i++
				} else {
					inSingle = false
				}
			}
			continue
		}
		switch c {
		case '"':
			inDouble = true
		case '\'':
			inSingle = true
		case '#':
			if i == 0 || s[i-1] == ' ' || s[i-1] == '\t' {
				return s[:i]
			}
		}
	}
	return s
}

func splitMappingLine(s string) (key, val string, ok bool) {
	if s == "" || s[0] == '[' || s[0] == '{' {
		return "", "", false
	}
	var inSingle, inDouble, escaped bool
	for i := 0; i < len(s); i++ {
		c := s[i]
		if escaped {
			escaped = false
			continue
		}
		if inDouble {
			if c == '\\' {
				escaped = true
			} else if c == '"' {
				inDouble = false
			}
			continue
		}
		if inSingle {
			if c == '\'' {
				if i+1 < len(s) && s[i+1] == '\'' {
					i++
				} else {
					inSingle = false
				}
			}
			continue
		}
		switch c {
		case '"':
			inDouble = true
		case '\'':
			inSingle = true
		case ':':
			if i+1 == len(s) || s[i+1] == ' ' || s[i+1] == '\t' {
				rawKey := strings.TrimSpace(s[:i])
				if rawKey == "" {
					return "", "", false
				}
				k, err := unquoteYAMLKey(rawKey)
				if err != nil {
					return "", "", false
				}
				return k, strings.TrimSpace(s[i+1:]), true
			}
		}
	}
	return "", "", false
}

func unquoteYAMLKey(raw string) (string, error) {
	if len(raw) >= 2 && raw[0] == '"' && raw[len(raw)-1] == '"' {
		return strconv.Unquote(raw)
	}
	if len(raw) >= 2 && raw[0] == '\'' && raw[len(raw)-1] == '\'' {
		return strings.ReplaceAll(raw[1:len(raw)-1], "''", "'"), nil
	}
	return raw, nil
}

func parseFlowOrScalar(s string, lineNum int) (any, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, nil
	}
	if s[0] == '[' {
		if s[len(s)-1] != ']' {
			return nil, fmt.Errorf("yaml line %d: unterminated flow sequence %q", lineNum, s)
		}
		inner := strings.TrimSpace(s[1 : len(s)-1])
		if inner == "" {
			return []any{}, nil
		}
		parts, err := splitFlowCSV(inner, lineNum)
		if err != nil {
			return nil, err
		}
		out := make([]any, 0, len(parts))
		for _, part := range parts {
			v, err := parseFlowOrScalar(part, lineNum)
			if err != nil {
				return nil, err
			}
			out = append(out, v)
		}
		return out, nil
	}
	if s[0] == '{' {
		if s[len(s)-1] != '}' {
			return nil, fmt.Errorf("yaml line %d: unterminated flow mapping %q", lineNum, s)
		}
		inner := strings.TrimSpace(s[1 : len(s)-1])
		if inner == "" {
			return map[string]any{}, nil
		}
		parts, err := splitFlowCSV(inner, lineNum)
		if err != nil {
			return nil, err
		}
		m := make(map[string]any, len(parts))
		for _, part := range parts {
			k, vPart, ok := splitFlowMappingEntry(part)
			if !ok {
				return nil, fmt.Errorf("yaml line %d: invalid flow mapping entry %q", lineNum, part)
			}
			v, err := parseFlowOrScalar(vPart, lineNum)
			if err != nil {
				return nil, err
			}
			m[k] = v
		}
		return m, nil
	}
	if s[0] == '"' {
		if len(s) < 2 || s[len(s)-1] != '"' {
			return nil, fmt.Errorf("yaml line %d: unterminated double-quoted string", lineNum)
		}
		v, err := strconv.Unquote(s)
		if err != nil {
			return nil, fmt.Errorf("yaml line %d: invalid double-quoted string: %w", lineNum, err)
		}
		return v, nil
	}
	if s[0] == '\'' {
		if len(s) < 2 || s[len(s)-1] != '\'' {
			return nil, fmt.Errorf("yaml line %d: unterminated single-quoted string", lineNum)
		}
		return strings.ReplaceAll(s[1:len(s)-1], "''", "'"), nil
	}
	return parsePlainScalar(s), nil
}

func splitFlowCSV(s string, lineNum int) ([]string, error) {
	var parts []string
	var inSingle, inDouble, escaped bool
	depth := 0
	start := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		if escaped {
			escaped = false
			continue
		}
		if inDouble {
			if c == '\\' {
				escaped = true
			} else if c == '"' {
				inDouble = false
			}
			continue
		}
		if inSingle {
			if c == '\'' {
				if i+1 < len(s) && s[i+1] == '\'' {
					i++
				} else {
					inSingle = false
				}
			}
			continue
		}
		switch c {
		case '"':
			inDouble = true
		case '\'':
			inSingle = true
		case '[', '{':
			depth++
		case ']', '}':
			depth--
			if depth < 0 {
				return nil, fmt.Errorf("yaml line %d: unexpected closing delimiter %q", lineNum, c)
			}
		case ',':
			if depth == 0 {
				parts = append(parts, strings.TrimSpace(s[start:i]))
				start = i + 1
			}
		}
	}
	if inSingle || inDouble || depth != 0 {
		return nil, fmt.Errorf("yaml line %d: unbalanced flow expression", lineNum)
	}
	if tail := strings.TrimSpace(s[start:]); tail != "" {
		parts = append(parts, tail)
	}
	return parts, nil
}

func splitFlowMappingEntry(s string) (key, val string, ok bool) {
	var inSingle, inDouble, escaped bool
	for i := 0; i < len(s); i++ {
		c := s[i]
		if escaped {
			escaped = false
			continue
		}
		if inDouble {
			if c == '\\' {
				escaped = true
			} else if c == '"' {
				inDouble = false
			}
			continue
		}
		if inSingle {
			if c == '\'' {
				if i+1 < len(s) && s[i+1] == '\'' {
					i++
				} else {
					inSingle = false
				}
			}
			continue
		}
		switch c {
		case '"':
			inDouble = true
		case '\'':
			inSingle = true
		case ':':
			rawKey := strings.TrimSpace(s[:i])
			if rawKey == "" {
				return "", "", false
			}
			k, err := unquoteYAMLKey(rawKey)
			if err != nil {
				return "", "", false
			}
			return k, strings.TrimSpace(s[i+1:]), true
		}
	}
	return "", "", false
}

func parsePlainScalar(s string) any {
	switch s {
	case "null", "Null", "NULL", "~":
		return nil
	case "true", "True", "TRUE":
		return true
	case "false", "False", "FALSE":
		return false
	}
	if isDecimalInt(s) {
		if n, err := strconv.ParseInt(s, 10, 64); err == nil {
			return n
		}
	}
	if isDecimalFloat(s) {
		if f, err := strconv.ParseFloat(s, 64); err == nil {
			return f
		}
	}
	return s
}

func isDecimalInt(s string) bool {
	if s == "" {
		return false
	}
	i := 0
	if s[0] == '-' || s[0] == '+' {
		i = 1
		if i == len(s) {
			return false
		}
	}
	if len(s)-i > 1 && s[i] == '0' {
		return false
	}
	for ; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func isDecimalFloat(s string) bool {
	if s == "" {
		return false
	}
	hasDotOrExp := false
	hasDigit := false
	i := 0
	if s[0] == '-' || s[0] == '+' {
		i = 1
	}
	for ; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= '0' && c <= '9':
			hasDigit = true
		case c == '.':
			hasDotOrExp = true
		case c == 'e' || c == 'E':
			hasDotOrExp = true
			if i+1 < len(s) && (s[i+1] == '+' || s[i+1] == '-') {
				i++
			}
		default:
			return false
		}
	}
	return hasDigit && hasDotOrExp
}
