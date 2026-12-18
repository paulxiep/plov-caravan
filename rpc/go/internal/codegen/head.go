package codegen

import (
	"bytes"
	"strings"
	"unicode"
	"unicode/utf8"
)

// GeneratedImportPath is the Go import path recognized in generated file heads.
const GeneratedImportPath = "github.com/paulxiep/caravan/rpc/go/generated"

// HeadKind classifies the result of scanning a Go source file's head.
type HeadKind string

const (
	HeadNone            HeadKind = "none"
	HeadWagon           HeadKind = "wagon"
	HeadCaller          HeadKind = "caller"
	HeadSourceMalformed HeadKind = "source-malformed"
	HeadMarkerNotListed HeadKind = "marker-not-listed"
	HeadMarkerMalformed HeadKind = "marker-malformed"
	HeadMarkerNotLit    HeadKind = "marker-not-literal"
)

// HeadResult is the outcome of ParseGoHead.
type HeadResult struct {
	Kind      HeadKind
	Form      string
	File      string
	Interface string
	Version   string
	Digest    string
	Line      int
	Column    int
}

// ParseGoHead parses the head of a Go source file independently of the root
// compiler module to detect caravan-gen-go wagon/caller markers.
func ParseGoHead(src []byte) HeadResult {
	mentionOff, found := findMention(src)
	if !found {
		return HeadResult{Kind: HeadNone}
	}
	mentionLine, mentionCol := lineCol(src, mentionOff)

	p := &headParser{
		src: src,
		pos: 0,
	}
	// Skip optional UTF-8 BOM at byte 0.
	if bytes.HasPrefix(src, []byte{0xEF, 0xBB, 0xBF}) {
		p.pos = 3
	}

	// 1. package <ident> ;
	tok := p.next()
	if tok.kind == tokErr {
		return HeadResult{Kind: HeadSourceMalformed, Line: tok.line, Column: tok.col}
	}
	if tok.kind != tokIdent || tok.text != "package" {
		return HeadResult{Kind: HeadMarkerNotListed, Line: mentionLine, Column: mentionCol}
	}
	pkgTok := p.next()
	if pkgTok.kind == tokErr {
		return HeadResult{Kind: HeadSourceMalformed, Line: pkgTok.line, Column: pkgTok.col}
	}
	if pkgTok.kind != tokIdent || pkgTok.text == "_" || isGoKeyword(pkgTok.text) {
		return HeadResult{Kind: HeadMarkerNotListed, Line: mentionLine, Column: mentionCol}
	}
	semi := p.next()
	if semi.kind == tokErr {
		return HeadResult{Kind: HeadSourceMalformed, Line: semi.line, Column: semi.col}
	}
	if semi.kind != tokSemi {
		return HeadResult{Kind: HeadMarkerNotListed, Line: mentionLine, Column: mentionCol}
	}

	// 2. Zero or more import declarations.
	caravanImports := 0
	caravanAlias := ""

	var nextTok headToken
	for {
		tok = p.next()
		if tok.kind == tokErr {
			return HeadResult{Kind: HeadSourceMalformed, Line: tok.line, Column: tok.col}
		}
		if tok.kind != tokIdent || tok.text != "import" {
			nextTok = tok
			break
		}
		// Single or grouped import.
		t := p.next()
		if t.kind == tokErr {
			return HeadResult{Kind: HeadSourceMalformed, Line: t.line, Column: t.col}
		}
		if t.kind == tokLParen {
			for {
				spec := p.next()
				if spec.kind == tokErr {
					return HeadResult{Kind: HeadSourceMalformed, Line: spec.line, Column: spec.col}
				}
				if spec.kind == tokRParen {
					break
				}
				alias, path, ok, errTok := p.parseImportSpec(spec)
				if errTok != nil {
					return HeadResult{Kind: HeadSourceMalformed, Line: errTok.line, Column: errTok.col}
				}
				if !ok {
					return HeadResult{Kind: HeadMarkerNotListed, Line: mentionLine, Column: mentionCol}
				}
				if path == GeneratedImportPath {
					caravanImports++
					caravanAlias = alias
				}
				after := p.next()
				if after.kind == tokErr {
					return HeadResult{Kind: HeadSourceMalformed, Line: after.line, Column: after.col}
				}
				if after.kind == tokRParen {
					break
				}
				if after.kind != tokSemi {
					return HeadResult{Kind: HeadMarkerNotListed, Line: mentionLine, Column: mentionCol}
				}
			}
			endImport := p.next()
			if endImport.kind == tokErr {
				return HeadResult{Kind: HeadSourceMalformed, Line: endImport.line, Column: endImport.col}
			}
			if endImport.kind != tokSemi {
				return HeadResult{Kind: HeadMarkerNotListed, Line: mentionLine, Column: mentionCol}
			}
		} else {
			alias, path, ok, errTok := p.parseImportSpec(t)
			if errTok != nil {
				return HeadResult{Kind: HeadSourceMalformed, Line: errTok.line, Column: errTok.col}
			}
			if !ok {
				return HeadResult{Kind: HeadMarkerNotListed, Line: mentionLine, Column: mentionCol}
			}
			if path == GeneratedImportPath {
				caravanImports++
				caravanAlias = alias
			}
			endImport := p.next()
			if endImport.kind == tokErr {
				return HeadResult{Kind: HeadSourceMalformed, Line: endImport.line, Column: endImport.col}
			}
			if endImport.kind != tokSemi {
				return HeadResult{Kind: HeadMarkerNotListed, Line: mentionLine, Column: mentionCol}
			}
		}
	}

	if caravanImports != 1 || caravanAlias != "_caravan" {
		return HeadResult{Kind: HeadMarkerNotListed, Line: mentionLine, Column: mentionCol}
	}

	// 3. var _ = _caravan . (MarkWagon | MarkCaller) (
	if nextTok.kind != tokIdent || nextTok.text != "var" {
		return HeadResult{Kind: HeadMarkerNotListed, Line: mentionLine, Column: mentionCol}
	}
	varLine, varCol := nextTok.line, nextTok.col

	blankTok := p.next()
	if blankTok.kind == tokErr {
		return HeadResult{Kind: HeadSourceMalformed, Line: blankTok.line, Column: blankTok.col}
	}
	if blankTok.kind != tokIdent || blankTok.text != "_" {
		return HeadResult{Kind: HeadMarkerNotListed, Line: mentionLine, Column: mentionCol}
	}
	eqTok := p.next()
	if eqTok.kind == tokErr {
		return HeadResult{Kind: HeadSourceMalformed, Line: eqTok.line, Column: eqTok.col}
	}
	if eqTok.kind != tokAssign {
		return HeadResult{Kind: HeadMarkerNotListed, Line: mentionLine, Column: mentionCol}
	}
	pkgRef := p.next()
	if pkgRef.kind == tokErr {
		return HeadResult{Kind: HeadSourceMalformed, Line: pkgRef.line, Column: pkgRef.col}
	}
	if pkgRef.kind != tokIdent || pkgRef.text != "_caravan" {
		return HeadResult{Kind: HeadMarkerNotListed, Line: mentionLine, Column: mentionCol}
	}
	dotTok := p.next()
	if dotTok.kind == tokErr {
		return HeadResult{Kind: HeadSourceMalformed, Line: dotTok.line, Column: dotTok.col}
	}
	if dotTok.kind != tokDot {
		return HeadResult{Kind: HeadMarkerNotListed, Line: mentionLine, Column: mentionCol}
	}
	fnTok := p.next()
	if fnTok.kind == tokErr {
		return HeadResult{Kind: HeadSourceMalformed, Line: fnTok.line, Column: fnTok.col}
	}
	var role HeadKind
	if fnTok.kind == tokIdent && fnTok.text == "MarkWagon" {
		role = HeadWagon
	} else if fnTok.kind == tokIdent && fnTok.text == "MarkCaller" {
		role = HeadCaller
	} else {
		return HeadResult{Kind: HeadMarkerNotListed, Line: mentionLine, Column: mentionCol}
	}
	lparen := p.next()
	if lparen.kind == tokErr {
		return HeadResult{Kind: HeadSourceMalformed, Line: lparen.line, Column: lparen.col}
	}
	if lparen.kind != tokLParen {
		return HeadResult{Kind: HeadMarkerNotListed, Line: mentionLine, Column: mentionCol}
	}

	// 4. Five double-quoted string literal arguments, optional trailing comma, ')'.
	var args [5]string
	for i := 0; i < 5; i++ {
		argTok := p.next()
		if argTok.kind == tokErr {
			return HeadResult{Kind: HeadSourceMalformed, Line: argTok.line, Column: argTok.col}
		}
		if argTok.kind == tokRParen || argTok.kind == tokComma || argTok.kind == tokEOF || argTok.kind == tokSemi {
			return HeadResult{Kind: HeadMarkerMalformed, Line: varLine, Column: varCol}
		}
		if argTok.kind != tokString {
			return HeadResult{Kind: HeadMarkerNotLit, Line: varLine, Column: varCol}
		}
		decoded, ok := decodeGoStringLiteral(argTok.text)
		if !ok {
			return HeadResult{Kind: HeadMarkerNotLit, Line: varLine, Column: varCol}
		}
		args[i] = decoded

		sep := p.next()
		if sep.kind == tokErr {
			return HeadResult{Kind: HeadSourceMalformed, Line: sep.line, Column: sep.col}
		}
		if i < 4 {
			if sep.kind == tokRParen || sep.kind == tokEOF || sep.kind == tokSemi {
				return HeadResult{Kind: HeadMarkerMalformed, Line: varLine, Column: varCol}
			}
			if sep.kind != tokComma {
				return HeadResult{Kind: HeadMarkerNotLit, Line: varLine, Column: varCol}
			}
		} else {
			if sep.kind == tokComma {
				closeTok := p.next()
				if closeTok.kind == tokErr {
					return HeadResult{Kind: HeadSourceMalformed, Line: closeTok.line, Column: closeTok.col}
				}
				if closeTok.kind != tokRParen {
					return HeadResult{Kind: HeadMarkerMalformed, Line: varLine, Column: varCol}
				}
			} else if sep.kind == tokEOF || sep.kind == tokSemi {
				return HeadResult{Kind: HeadMarkerMalformed, Line: varLine, Column: varCol}
			} else if sep.kind != tokRParen {
				return HeadResult{Kind: HeadMarkerNotLit, Line: varLine, Column: varCol}
			}
		}
	}

	// 5. Statement must end at ';', newline (inserted ';'), or EOF.
	endTok := p.next()
	if endTok.kind == tokErr {
		return HeadResult{Kind: HeadSourceMalformed, Line: endTok.line, Column: endTok.col}
	}
	if endTok.kind != tokSemi && endTok.kind != tokEOF {
		return HeadResult{Kind: HeadMarkerMalformed, Line: varLine, Column: varCol}
	}

	// 6. First argument must be "go".
	if args[0] != "go" {
		return HeadResult{Kind: HeadMarkerMalformed, Line: varLine, Column: varCol}
	}

	return HeadResult{
		Kind:      role,
		Form:      args[0],
		File:      args[1],
		Interface: args[2],
		Version:   args[3],
		Digest:    args[4],
		Line:      varLine,
		Column:    varCol,
	}
}

func (p *headParser) parseImportSpec(first headToken) (alias, path string, ok bool, errTok *headToken) {
	switch first.kind {
	case tokString:
		s, good := decodeGoStringLiteral(first.text)
		return "", s, good, nil
	case tokRawString:
		s := strings.ReplaceAll(first.text[1:len(first.text)-1], "\r", "")
		return "", s, utf8.ValidString(s), nil
	case tokDot:
		alias = "."
	case tokIdent:
		if isGoKeyword(first.text) {
			return "", "", false, nil
		}
		alias = first.text
	default:
		return "", "", false, nil
	}

	pathTok := p.next()
	if pathTok.kind == tokErr {
		return "", "", false, &pathTok
	}
	switch pathTok.kind {
	case tokString:
		s, good := decodeGoStringLiteral(pathTok.text)
		return alias, s, good, nil
	case tokRawString:
		s := strings.ReplaceAll(pathTok.text[1:len(pathTok.text)-1], "\r", "")
		return alias, s, utf8.ValidString(s), nil
	default:
		return "", "", false, nil
	}
}

func findMention(src []byte) (int, bool) {
	dquote := []byte(`"` + GeneratedImportPath + `"`)
	bquote := []byte("`" + GeneratedImportPath + "`")
	i1 := bytes.Index(src, dquote)
	i2 := bytes.Index(src, bquote)
	switch {
	case i1 < 0 && i2 < 0:
		return -1, false
	case i1 < 0:
		return i2, true
	case i2 < 0:
		return i1, true
	case i1 <= i2:
		return i1, true
	default:
		return i2, true
	}
}

func lineCol(src []byte, off int) (int, int) {
	line := 1
	lastNL := -1
	for i := 0; i < off && i < len(src); i++ {
		if src[i] == '\n' {
			line++
			lastNL = i
		}
	}
	return line, off - lastNL
}

type headTokKind uint8

const (
	tokEOF headTokKind = iota
	tokErr
	tokIdent
	tokString
	tokRawString
	tokLParen
	tokRParen
	tokComma
	tokDot
	tokAssign
	tokSemi
	tokOther
)

type headToken struct {
	kind headTokKind
	text string
	line int
	col  int
}

type headParser struct {
	src        []byte
	pos        int
	insertSemi bool
}

func (p *headParser) next() headToken {
	for p.pos < len(p.src) {
		b := p.src[p.pos]
		if b == ' ' || b == '\t' || b == '\r' {
			p.pos++
			continue
		}
		if b == '\n' {
			if p.insertSemi {
				p.insertSemi = false
				line, col := lineCol(p.src, p.pos)
				p.pos++
				return headToken{kind: tokSemi, text: ";", line: line, col: col}
			}
			p.pos++
			continue
		}
		if b == '/' && p.pos+1 < len(p.src) {
			if p.src[p.pos+1] == '/' {
				p.pos += 2
				for p.pos < len(p.src) && p.src[p.pos] != '\n' {
					p.pos++
				}
				continue
			}
			if p.src[p.pos+1] == '*' {
				start := p.pos
				p.pos += 2
				closed := false
				hasNL := false
				for p.pos+1 < len(p.src) {
					if p.src[p.pos] == '\n' {
						hasNL = true
					}
					if p.src[p.pos] == '*' && p.src[p.pos+1] == '/' {
						p.pos += 2
						closed = true
						break
					}
					p.pos++
				}
				if !closed {
					line, col := lineCol(p.src, start)
					return headToken{kind: tokErr, line: line, col: col}
				}
				if hasNL && p.insertSemi {
					p.insertSemi = false
					line, col := lineCol(p.src, p.pos)
					return headToken{kind: tokSemi, text: ";", line: line, col: col}
				}
				continue
			}
		}
		break
	}

	if p.pos >= len(p.src) {
		if p.insertSemi {
			p.insertSemi = false
			line, col := lineCol(p.src, p.pos)
			return headToken{kind: tokSemi, text: ";", line: line, col: col}
		}
		line, col := lineCol(p.src, p.pos)
		return headToken{kind: tokEOF, line: line, col: col}
	}

	start := p.pos
	line, col := lineCol(p.src, start)
	b := p.src[p.pos]

	switch b {
	case '(':
		p.pos++
		p.insertSemi = false
		return headToken{kind: tokLParen, text: "(", line: line, col: col}
	case ')':
		p.pos++
		p.insertSemi = true
		return headToken{kind: tokRParen, text: ")", line: line, col: col}
	case ',':
		p.pos++
		p.insertSemi = false
		return headToken{kind: tokComma, text: ",", line: line, col: col}
	case '.':
		p.pos++
		p.insertSemi = false
		return headToken{kind: tokDot, text: ".", line: line, col: col}
	case '=':
		if p.pos+1 < len(p.src) && p.src[p.pos+1] == '=' {
			p.pos += 2
			p.insertSemi = false
			return headToken{kind: tokOther, text: "==", line: line, col: col}
		}
		p.pos++
		p.insertSemi = false
		return headToken{kind: tokAssign, text: "=", line: line, col: col}
	case ';':
		p.pos++
		p.insertSemi = false
		return headToken{kind: tokSemi, text: ";", line: line, col: col}
	case '"':
		p.pos++
		for p.pos < len(p.src) {
			c := p.src[p.pos]
			if c == '\n' {
				return headToken{kind: tokErr, line: line, col: col}
			}
			if c == '\\' {
				if p.pos+1 >= len(p.src) || p.src[p.pos+1] == '\n' {
					return headToken{kind: tokErr, line: line, col: col}
				}
				p.pos += 2
				continue
			}
			if c == '"' {
				p.pos++
				p.insertSemi = true
				return headToken{kind: tokString, text: string(p.src[start:p.pos]), line: line, col: col}
			}
			p.pos++
		}
		return headToken{kind: tokErr, line: line, col: col}
	case '`':
		p.pos++
		for p.pos < len(p.src) {
			if p.src[p.pos] == '`' {
				p.pos++
				p.insertSemi = true
				return headToken{kind: tokRawString, text: string(p.src[start:p.pos]), line: line, col: col}
			}
			p.pos++
		}
		return headToken{kind: tokErr, line: line, col: col}
	}

	r, size := utf8.DecodeRune(p.src[p.pos:])
	if r == '_' || unicode.IsLetter(r) {
		p.pos += size
		for p.pos < len(p.src) {
			r2, sz2 := utf8.DecodeRune(p.src[p.pos:])
			if r2 == '_' || unicode.IsLetter(r2) || unicode.IsDigit(r2) {
				p.pos += sz2
			} else {
				break
			}
		}
		text := string(p.src[start:p.pos])
		p.insertSemi = !isGoKeyword(text) || text == "break" || text == "continue" || text == "fallthrough" || text == "return"
		return headToken{kind: tokIdent, text: text, line: line, col: col}
	}

	p.pos += size
	p.insertSemi = false
	return headToken{kind: tokOther, text: string(p.src[start:p.pos]), line: line, col: col}
}

func decodeGoStringLiteral(lit string) (string, bool) {
	if len(lit) < 2 || lit[0] != '"' || lit[len(lit)-1] != '"' {
		return "", false
	}
	inner := lit[1 : len(lit)-1]
	var out []byte
	for i := 0; i < len(inner); {
		c := inner[i]
		if c != '\\' {
			out = append(out, c)
			i++
			continue
		}
		i++
		if i >= len(inner) {
			return "", false
		}
		esc := inner[i]
		i++
		switch esc {
		case 'a':
			out = append(out, '\a')
		case 'b':
			out = append(out, '\b')
		case 'f':
			out = append(out, '\f')
		case 'n':
			out = append(out, '\n')
		case 'r':
			out = append(out, '\r')
		case 't':
			out = append(out, '\t')
		case 'v':
			out = append(out, '\v')
		case '\\':
			out = append(out, '\\')
		case '"':
			out = append(out, '"')
		case 'x':
			if i+2 > len(inner) {
				return "", false
			}
			v, ok := parseHex(inner[i : i+2])
			if !ok {
				return "", false
			}
			out = append(out, byte(v))
			i += 2
		case 'u':
			if i+4 > len(inner) {
				return "", false
			}
			v, ok := parseHex(inner[i : i+4])
			if !ok || (v >= 0xD800 && v <= 0xDFFF) {
				return "", false
			}
			out = utf8.AppendRune(out, rune(v))
			i += 4
		case 'U':
			if i+8 > len(inner) {
				return "", false
			}
			v, ok := parseHex(inner[i : i+8])
			if !ok || v > 0x10FFFF || (v >= 0xD800 && v <= 0xDFFF) {
				return "", false
			}
			out = utf8.AppendRune(out, rune(v))
			i += 8
		case '0', '1', '2', '3', '4', '5', '6', '7':
			if i+2 > len(inner) {
				return "", false
			}
			d1, d2, d3 := esc-'0', inner[i]-'0', inner[i+1]-'0'
			if d2 > 7 || d3 > 7 {
				return "", false
			}
			v := int(d1)*64 + int(d2)*8 + int(d3)
			if v > 255 {
				return "", false
			}
			out = append(out, byte(v))
			i += 2
		default:
			return "", false
		}
	}
	if !utf8.Valid(out) {
		return "", false
	}
	return string(out), true
}

func parseHex(s string) (uint32, bool) {
	var v uint32
	for i := 0; i < len(s); i++ {
		c := s[i]
		v <<= 4
		switch {
		case c >= '0' && c <= '9':
			v |= uint32(c - '0')
		case c >= 'a' && c <= 'f':
			v |= uint32(c - 'a' + 10)
		case c >= 'A' && c <= 'F':
			v |= uint32(c - 'A' + 10)
		default:
			return 0, false
		}
	}
	return v, true
}

func isGoKeyword(s string) bool {
	switch s {
	case "break", "case", "chan", "const", "continue",
		"default", "defer", "else", "fallthrough", "for",
		"func", "go", "goto", "if", "import",
		"interface", "map", "package", "range", "return",
		"select", "struct", "switch", "type", "var":
		return true
	}
	return false
}
