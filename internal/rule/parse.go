package rule

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"
)

type tokKind int

const (
	tokIdent tokKind = iota
	tokString
	tokNumber
	tokOp
	tokLParen
	tokRParen
)

type token struct {
	kind tokKind
	text string
	num  int64
}

func isIdentRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '-' || r == '.'
}

func lex(src string) ([]token, error) {
	var out []token
	rs := []rune(src)
	for i := 0; i < len(rs); {
		c := rs[i]
		switch {
		case unicode.IsSpace(c):
			i++
		case c == '(':
			out = append(out, token{kind: tokLParen, text: "("})
			i++
		case c == ')':
			out = append(out, token{kind: tokRParen, text: ")"})
			i++
		case c == '"' || c == '\'':
			quote := c
			i++
			start := i
			for i < len(rs) && rs[i] != quote {
				i++
			}
			if i >= len(rs) {
				return nil, fmt.Errorf("unterminated string")
			}
			out = append(out, token{kind: tokString, text: string(rs[start:i])})
			i++
		case strings.ContainsRune("<>=!&|", c):
			// Two-character operators first, so that "<=" is not read as "<".
			if i+1 < len(rs) {
				two := string(rs[i : i+2])
				switch two {
				case "==", "!=", "<=", ">=", "&&", "||":
					out = append(out, token{kind: tokOp, text: two})
					i += 2
					continue
				}
			}
			switch c {
			case '<', '>':
				out = append(out, token{kind: tokOp, text: string(c)})
				i++
			case '!':
				out = append(out, token{kind: tokOp, text: "!"})
				i++
			case '=':
				// A single "=" is almost certainly a mistyped "==". Saying so
				// beats a parse error that names a character.
				return nil, fmt.Errorf("use == for comparison, not =")
			default:
				return nil, fmt.Errorf("stray %q — did you mean %q?", string(c), string(c)+string(c))
			}
		case unicode.IsDigit(c):
			start := i
			for i < len(rs) && (unicode.IsDigit(rs[i]) || rs[i] == '.') {
				i++
			}
			digits := string(rs[start:i])
			// A size suffix binds to the number: 5G, 100M, 2T — and "8 GiB"
			// with a space, because that is how a person writes it.
			j := i
			for j < len(rs) && (rs[j] == ' ' || rs[j] == '\t') {
				j++
			}
			suffix := ""
			if j < len(rs) && strings.ContainsRune("KMGTPkmgtp", rs[j]) {
				end := j + 1
				for end < len(rs) && (rs[end] == 'i' || rs[end] == 'B' || rs[end] == 'b') {
					end++
				}
				// Only a suffix if it ends there. Otherwise it is the start of
				// an identifier that happens to begin with G, and eating it
				// would turn a typo into a baffling error somewhere else.
				if end >= len(rs) || !isIdentRune(rs[end]) {
					suffix = string(rs[j:end])
					i = end
				}
			}
			text := digits + suffix
			n, err := parseSize(text)
			if err != nil {
				return nil, err
			}
			out = append(out, token{kind: tokNumber, text: text, num: n})
		case unicode.IsLetter(c) || c == '_':
			start := i
			for i < len(rs) && (unicode.IsLetter(rs[i]) || unicode.IsDigit(rs[i]) || rs[i] == '_' || rs[i] == '-' || rs[i] == '.') {
				i++
			}
			out = append(out, token{kind: tokIdent, text: string(rs[start:i])})
		default:
			return nil, fmt.Errorf("unexpected character %q", string(c))
		}
	}
	return out, nil
}

// parseSize reads the sizes people write in rules. Shares its shape with the
// marker's capacity_hint parser, but lives here so this package depends on
// nothing.
func parseSize(s string) (int64, error) {
	s = strings.TrimSpace(s)
	s = strings.TrimSuffix(strings.TrimSuffix(s, "B"), "b")
	s = strings.TrimSuffix(s, "i")
	mult := int64(1)
	if s != "" {
		switch last := s[len(s)-1]; last {
		case 'K', 'k':
			mult = 1 << 10
		case 'M', 'm':
			mult = 1 << 20
		case 'G', 'g':
			mult = 1 << 30
		case 'T', 't':
			mult = 1 << 40
		case 'P', 'p':
			mult = 1 << 50
		}
		if mult > 1 {
			s = s[:len(s)-1]
		}
	}
	if s == "" {
		return 0, fmt.Errorf("missing number before the size suffix")
	}
	if n, err := strconv.ParseInt(s, 10, 64); err == nil {
		if mult > 1 && n > (1<<62)/mult {
			return 0, fmt.Errorf("%q is too large", s)
		}
		return n * mult, nil
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0, fmt.Errorf("%q is not a number", s)
	}
	return int64(f * float64(mult)), nil
}

type parser struct {
	toks []token
	i    int
	src  string
}

func (p *parser) done() bool { return p.i >= len(p.toks) }
func (p *parser) peek() token {
	if p.done() {
		return token{text: "end of expression"}
	}
	return p.toks[p.i]
}
func (p *parser) next() token { t := p.peek(); p.i++; return t }

func (p *parser) acceptOp(text string) bool {
	if !p.done() && p.toks[p.i].kind == tokOp && p.toks[p.i].text == text {
		p.i++
		return true
	}
	return false
}

func (p *parser) parseOr() (node, error) {
	l, err := p.parseAnd()
	if err != nil {
		return nil, err
	}
	for p.acceptOp("||") {
		r, err := p.parseAnd()
		if err != nil {
			return nil, err
		}
		l = orNode{l, r}
	}
	return l, nil
}

func (p *parser) parseAnd() (node, error) {
	l, err := p.parseUnary()
	if err != nil {
		return nil, err
	}
	for p.acceptOp("&&") {
		r, err := p.parseUnary()
		if err != nil {
			return nil, err
		}
		l = andNode{l, r}
	}
	return l, nil
}

func (p *parser) parseUnary() (node, error) {
	if p.acceptOp("!") {
		n, err := p.parseUnary()
		if err != nil {
			return nil, err
		}
		return notNode{n}, nil
	}
	return p.parseTerm()
}

func (p *parser) parseTerm() (node, error) {
	if p.done() {
		return nil, fmt.Errorf("expression ends early")
	}
	t := p.next()

	if t.kind == tokLParen {
		n, err := p.parseOr()
		if err != nil {
			return nil, err
		}
		if p.done() || p.peek().kind != tokRParen {
			return nil, fmt.Errorf("missing closing parenthesis")
		}
		p.i++
		return n, nil
	}

	// `"bootstrap" in labels`
	if t.kind == tokString {
		if !p.done() && p.peek().kind == tokIdent && p.peek().text == "in" {
			p.i++
			if p.done() || p.peek().kind != tokIdent {
				return nil, fmt.Errorf("`in` needs a field name after it")
			}
			field := p.next().text
			if !knownField(field) {
				return nil, unknownField(field)
			}
			return inNode{lit: t.text, field: field}, nil
		}
		return nil, fmt.Errorf("a bare string %q is not a condition — write `field == %q`", t.text, t.text)
	}

	if t.kind != tokIdent {
		return nil, fmt.Errorf("expected a field name, got %q", t.text)
	}
	field := t.text
	if !knownField(field) {
		return nil, unknownField(field)
	}
	if p.done() || p.peek().kind != tokOp {
		return nil, fmt.Errorf("field %q needs a comparison after it (==, !=, <, <=, >, >=)", field)
	}
	op := p.next().text
	switch op {
	case "==", "!=", "<", "<=", ">", ">=":
	default:
		return nil, fmt.Errorf("%q is not a comparison operator", op)
	}
	if p.done() {
		return nil, fmt.Errorf("field %q %s what?", field, op)
	}
	v := p.next()
	switch v.kind {
	case tokNumber:
		return cmpNode{field: field, op: op, lit: Number(v.num)}, nil
	case tokString, tokIdent:
		lit := String(v.text)
		if r, ok := rankOf(field, v.text); ok {
			lit = Ranked(v.text, r)
		} else if ranked(field) {
			// A ranked field compared against a value that is not one of its
			// values is a typo, and one that would silently never match.
			return nil, fmt.Errorf("%q is not a valid %s — expected one of %s",
				v.text, field, strings.Join(valuesOf(field), ", "))
		}
		return cmpNode{field: field, op: op, lit: lit}, nil
	default:
		return nil, fmt.Errorf("expected a value after %s, got %q", op, v.text)
	}
}

func unknownField(name string) error {
	return fmt.Errorf("unknown field %q — the fields a rule may use are: %s",
		name, strings.Join(Fields, ", "))
}

// ranks are the ordered scales, so `recoverability >= source_available_but_not_verified`
// means "this or worse" rather than a string comparison nobody could predict.
var ranks = map[string]map[string]int{
	"recoverability": {
		"fully_recoverable_offline":         0,
		"recoverable_with_cached_toolchain": 1,
		"source_available_but_not_verified": 2,
		"unknown":                           3,
		"not_recoverable_offline":           4,
	},
	"bootstrap_role": {
		"optional":  0,
		"useful":    1,
		"essential": 2,
	},
}

func ranked(field string) bool { _, ok := ranks[field]; return ok }

func rankOf(field, value string) (int, bool) {
	m, ok := ranks[field]
	if !ok {
		return 0, false
	}
	r, ok := m[value]
	return r, ok
}

func valuesOf(field string) []string {
	m := ranks[field]
	out := make([]string, 0, len(m))
	// Ordered by rank so the message reads as the scale it is.
	for i := 0; i < len(m); i++ {
		for k, v := range m {
			if v == i {
				out = append(out, k)
			}
		}
	}
	return out
}
