package caravanrpc

import (
	"errors"
	"math"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

type peerEntry struct {
	mode            string // "inproc", "http", "function"
	url             string
	hasURL          bool
	urlSetting      string
	hasURLSetting   bool
	tokenSetting    string
	hasTokenSetting bool
	timeoutMs       int64
	hasTimeoutMs    bool
}

var (
	reInterfaceName   = regexp.MustCompile(`^[A-Z][A-Za-z0-9]*$`)
	reSettingName     = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	rePositiveInteger = regexp.MustCompile(`^[1-9][0-9]*$`)
)

func parsePositiveInt64(raw string) (int64, bool) {
	if !rePositiveInteger.MatchString(raw) {
		return 0, false
	}
	v, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		if errors.Is(err, strconv.ErrRange) {
			return math.MaxInt64, true
		}
		return 0, false
	}
	return v, true
}

// Strict JSON parser for CARAVAN_RPC_PEERS (max depth 2: outer object -> entry
// objects -> primitive values). Rejects invalid UTF-8, UTF-8 BOM, lone
// surrogates, duplicate keys, non-RFC-8259 syntax, nesting deeper than 2, and
// trailing tokens while preserving raw number tokens for exact positive-integer
// checks.

type peerJSONKind uint8

const (
	peerJSONString peerJSONKind = iota
	peerJSONNumber
	peerJSONOther
)

type peerJSONValue struct {
	kind peerJSONKind
	str  string
	raw  string
}

type peerJSONParser struct {
	src string
	pos int
}

func (p *peerJSONParser) skipWS() {
	for p.pos < len(p.src) {
		switch p.src[p.pos] {
		case ' ', '\t', '\r', '\n':
			p.pos++
		default:
			return
		}
	}
}

func (p *peerJSONParser) parseHex4() (rune, bool) {
	if p.pos+4 > len(p.src) {
		return 0, false
	}
	var r rune
	for i := 0; i < 4; i++ {
		b := p.src[p.pos+i]
		r <<= 4
		switch {
		case b >= '0' && b <= '9':
			r |= rune(b - '0')
		case b >= 'a' && b <= 'f':
			r |= rune(b - 'a' + 10)
		case b >= 'A' && b <= 'F':
			r |= rune(b - 'A' + 10)
		default:
			return 0, false
		}
	}
	p.pos += 4
	return r, true
}

func (p *peerJSONParser) parseString() (string, bool) {
	if p.pos >= len(p.src) || p.src[p.pos] != '"' {
		return "", false
	}
	p.pos++
	var sb strings.Builder
	for p.pos < len(p.src) {
		b := p.src[p.pos]
		if b == '"' {
			p.pos++
			return sb.String(), true
		}
		if b < 0x20 {
			return "", false
		}
		if b == '\\' {
			p.pos++
			if p.pos >= len(p.src) {
				return "", false
			}
			esc := p.src[p.pos]
			p.pos++
			switch esc {
			case '"', '\\', '/':
				sb.WriteByte(esc)
			case 'b':
				sb.WriteByte('\b')
			case 'f':
				sb.WriteByte('\f')
			case 'n':
				sb.WriteByte('\n')
			case 'r':
				sb.WriteByte('\r')
			case 't':
				sb.WriteByte('\t')
			case 'u':
				r1, ok := p.parseHex4()
				if !ok {
					return "", false
				}
				if r1 >= 0xDC00 && r1 <= 0xDFFF {
					// Lone low surrogate.
					return "", false
				}
				if r1 >= 0xD800 && r1 <= 0xDBFF {
					// High surrogate must be followed immediately by \u + low surrogate.
					if p.pos+2 > len(p.src) || p.src[p.pos] != '\\' || p.src[p.pos+1] != 'u' {
						return "", false
					}
					p.pos += 2
					r2, ok := p.parseHex4()
					if !ok || r2 < 0xDC00 || r2 > 0xDFFF {
						return "", false
					}
					sb.WriteRune(utf16.DecodeRune(r1, r2))
				} else {
					sb.WriteRune(r1)
				}
			default:
				return "", false
			}
			continue
		}
		sb.WriteByte(b)
		p.pos++
	}
	return "", false
}

func (p *peerJSONParser) parseNumber() (string, bool) {
	start := p.pos
	if p.pos < len(p.src) && p.src[p.pos] == '-' {
		p.pos++
	}
	if p.pos >= len(p.src) {
		return "", false
	}
	if p.src[p.pos] == '0' {
		p.pos++
	} else if p.src[p.pos] >= '1' && p.src[p.pos] <= '9' {
		p.pos++
		for p.pos < len(p.src) && isASCIIDigit(p.src[p.pos]) {
			p.pos++
		}
	} else {
		return "", false
	}
	if p.pos < len(p.src) && p.src[p.pos] == '.' {
		p.pos++
		if p.pos >= len(p.src) || !isASCIIDigit(p.src[p.pos]) {
			return "", false
		}
		for p.pos < len(p.src) && isASCIIDigit(p.src[p.pos]) {
			p.pos++
		}
	}
	if p.pos < len(p.src) && (p.src[p.pos] == 'e' || p.src[p.pos] == 'E') {
		p.pos++
		if p.pos < len(p.src) && (p.src[p.pos] == '+' || p.src[p.pos] == '-') {
			p.pos++
		}
		if p.pos >= len(p.src) || !isASCIIDigit(p.src[p.pos]) {
			return "", false
		}
		for p.pos < len(p.src) && isASCIIDigit(p.src[p.pos]) {
			p.pos++
		}
	}
	return p.src[start:p.pos], true
}

func (p *peerJSONParser) parsePrimitive() (peerJSONValue, bool) {
	p.skipWS()
	if p.pos >= len(p.src) {
		return peerJSONValue{}, false
	}
	switch p.src[p.pos] {
	case '"':
		s, ok := p.parseString()
		if !ok {
			return peerJSONValue{}, false
		}
		return peerJSONValue{kind: peerJSONString, str: s}, true
	case '-', '0', '1', '2', '3', '4', '5', '6', '7', '8', '9':
		raw, ok := p.parseNumber()
		if !ok {
			return peerJSONValue{}, false
		}
		return peerJSONValue{kind: peerJSONNumber, raw: raw}, true
	case 't':
		if strings.HasPrefix(p.src[p.pos:], "true") {
			p.pos += 4
			return peerJSONValue{kind: peerJSONOther}, true
		}
		return peerJSONValue{}, false
	case 'f':
		if strings.HasPrefix(p.src[p.pos:], "false") {
			p.pos += 5
			return peerJSONValue{kind: peerJSONOther}, true
		}
		return peerJSONValue{}, false
	case 'n':
		if strings.HasPrefix(p.src[p.pos:], "null") {
			p.pos += 4
			return peerJSONValue{kind: peerJSONOther}, true
		}
		return peerJSONValue{}, false
	default:
		// Rejects nested objects/arrays (depth > 2) and invalid tokens.
		return peerJSONValue{}, false
	}
}

func (p *peerJSONParser) parseEntryObject() (map[string]peerJSONValue, bool) {
	p.skipWS()
	if p.pos >= len(p.src) || p.src[p.pos] != '{' {
		return nil, false
	}
	p.pos++
	out := make(map[string]peerJSONValue)
	p.skipWS()
	if p.pos < len(p.src) && p.src[p.pos] == '}' {
		p.pos++
		return out, true
	}
	for {
		p.skipWS()
		key, ok := p.parseString()
		if !ok {
			return nil, false
		}
		if _, dup := out[key]; dup {
			return nil, false
		}
		p.skipWS()
		if p.pos >= len(p.src) || p.src[p.pos] != ':' {
			return nil, false
		}
		p.pos++
		val, ok := p.parsePrimitive()
		if !ok {
			return nil, false
		}
		out[key] = val
		p.skipWS()
		if p.pos >= len(p.src) {
			return nil, false
		}
		if p.src[p.pos] == '}' {
			p.pos++
			return out, true
		}
		if p.src[p.pos] != ',' {
			return nil, false
		}
		p.pos++
	}
}

func parsePeers(source string) (map[string]peerEntry, bool) {
	if !utf8.ValidString(source) || strings.HasPrefix(source, "\xef\xbb\xbf") {
		return nil, false
	}
	p := &peerJSONParser{src: source}
	p.skipWS()
	if p.pos >= len(p.src) || p.src[p.pos] != '{' {
		return nil, false
	}
	p.pos++
	rawTable := make(map[string]map[string]peerJSONValue)
	p.skipWS()
	if p.pos < len(p.src) && p.src[p.pos] == '}' {
		p.pos++
	} else {
		for {
			p.skipWS()
			ifaceName, ok := p.parseString()
			if !ok {
				return nil, false
			}
			if _, dup := rawTable[ifaceName]; dup {
				return nil, false
			}
			p.skipWS()
			if p.pos >= len(p.src) || p.src[p.pos] != ':' {
				return nil, false
			}
			p.pos++
			fields, ok := p.parseEntryObject()
			if !ok {
				return nil, false
			}
			rawTable[ifaceName] = fields
			p.skipWS()
			if p.pos >= len(p.src) {
				return nil, false
			}
			if p.src[p.pos] == '}' {
				p.pos++
				break
			}
			if p.src[p.pos] != ',' {
				return nil, false
			}
			p.pos++
		}
	}
	p.skipWS()
	if p.pos != len(p.src) {
		return nil, false
	}

	out := make(map[string]peerEntry, len(rawTable))
	for name, fields := range rawTable {
		if !reInterfaceName.MatchString(name) {
			return nil, false
		}
		entry, ok := parsePeerEntry(fields)
		if !ok {
			return nil, false
		}
		out[name] = entry
	}
	return out, true
}

func parsePeerEntry(fields map[string]peerJSONValue) (peerEntry, bool) {
	modeVal, ok := fields["mode"]
	if !ok || modeVal.kind != peerJSONString {
		return peerEntry{}, false
	}
	var mode string
	switch modeVal.str {
	case "inproc":
		mode = "inproc"
	case "http":
		mode = "http"
	case "function", "lambda":
		mode = "function"
	default:
		return peerEntry{}, false
	}

	// Verify all keys are allowed for this mode.
	for k := range fields {
		switch mode {
		case "inproc":
			if k != "mode" {
				return peerEntry{}, false
			}
		case "http":
			switch k {
			case "mode", "url", "urlSetting", "tokenSetting", "timeout_ms":
			default:
				return peerEntry{}, false
			}
		case "function":
			switch k {
			case "mode", "url", "function_url", "timeout_ms":
			default:
				return peerEntry{}, false
			}
		}
	}

	entry := peerEntry{mode: mode}
	if tVal, hasTimeout := fields["timeout_ms"]; hasTimeout {
		if tVal.kind != peerJSONNumber {
			return peerEntry{}, false
		}
		ms, ok := parsePositiveInt64(tVal.raw)
		if !ok {
			return peerEntry{}, false
		}
		entry.timeoutMs = ms
		entry.hasTimeoutMs = true
	}

	if mode == "inproc" {
		return entry, true
	}

	if mode == "function" {
		uVal, hasU := fields["url"]
		fuVal, hasFU := fields["function_url"]
		if hasU == hasFU {
			return peerEntry{}, false
		}
		chosen := uVal
		if hasFU {
			chosen = fuVal
		}
		if chosen.kind != peerJSONString {
			return peerEntry{}, false
		}
		if _, ok := parseBaseAddress(chosen.str); !ok {
			return peerEntry{}, false
		}
		entry.url = chosen.str
		entry.hasURL = true
		return entry, true
	}

	// mode == "http"
	uVal, hasU := fields["url"]
	usVal, hasUS := fields["urlSetting"]
	if hasU == hasUS {
		return peerEntry{}, false
	}
	if hasU {
		if uVal.kind != peerJSONString {
			return peerEntry{}, false
		}
		if _, ok := parseBaseAddress(uVal.str); !ok {
			return peerEntry{}, false
		}
		entry.url = uVal.str
		entry.hasURL = true
	}
	if hasUS {
		if usVal.kind != peerJSONString || !reSettingName.MatchString(usVal.str) {
			return peerEntry{}, false
		}
		entry.urlSetting = usVal.str
		entry.hasURLSetting = true
	}
	if tsVal, hasTS := fields["tokenSetting"]; hasTS {
		if tsVal.kind != peerJSONString || !reSettingName.MatchString(tsVal.str) {
			return peerEntry{}, false
		}
		entry.tokenSetting = tsVal.str
		entry.hasTokenSetting = true
	}
	return entry, true
}
