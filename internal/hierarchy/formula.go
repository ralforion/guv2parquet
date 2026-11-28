package hierarchy

import (
	"errors"
	"fmt"
	"strings"
	"unicode"

	"github.com/xuri/excelize/v2"
)

// Term is one cell referenced by a formula with its sign (+1 / -1).
type Term struct {
	Row, Col  int
	Sign      int
	FromRange bool // expanded from a SUM() range (may cover empty rows)
}

// ErrUnsupportedFormula marks formulas that are not plain sums of cells:
// constants, products, other functions, references to other sheets, ...
var ErrUnsupportedFormula = errors.New("unsupported formula")

// ParseFormula parses a sum formula built from cell references, + and -,
// parentheses and SUM() with ranges ("C3+C4", "SUM(D12;D20)-D35",
// "D41-SUM(D42:D50)", "-(C3+C4)"). Ranges are expanded cell by cell. The
// leading "=" is optional.
func ParseFormula(f string) ([]Term, error) {
	p := &formulaParser{src: strings.TrimPrefix(strings.TrimSpace(f), "=")}
	if p.src == "" {
		return nil, fmt.Errorf("%w: empty", ErrUnsupportedFormula)
	}
	if err := p.lex(); err != nil {
		return nil, err
	}
	var terms []Term
	if err := p.expr(1, &terms); err != nil {
		return nil, err
	}
	if p.pos != len(p.toks) {
		return nil, fmt.Errorf("%w: unexpected %q in %q", ErrUnsupportedFormula, p.toks[p.pos].text, f)
	}
	return terms, nil
}

type tokKind int

const (
	tokRef tokKind = iota + 1
	tokFunc
	tokOp // + - ( ) , ; :
)

type token struct {
	kind     tokKind
	text     string
	row, col int // tokRef
}

type formulaParser struct {
	src  string
	toks []token
	pos  int
}

func (p *formulaParser) lex() error {
	s := p.src
	for i := 0; i < len(s); {
		c := rune(s[i])
		switch {
		case unicode.IsSpace(c):
			i++
		case strings.ContainsRune("+-(),;:", c):
			p.toks = append(p.toks, token{kind: tokOp, text: string(c)})
			i++
		case c == '$' || unicode.IsLetter(c):
			j := i
			for j < len(s) && (s[j] == '$' || s[j] == '.' || s[j] == '_' || unicode.IsLetter(rune(s[j])) || unicode.IsDigit(rune(s[j]))) {
				j++
			}
			word := s[i:j]
			if j < len(s) && s[j] == '!' {
				return fmt.Errorf("%w: reference to another sheet in %q", ErrUnsupportedFormula, p.src)
			}
			if j < len(s) && s[j] == '(' {
				p.toks = append(p.toks, token{kind: tokFunc, text: strings.ToUpper(word)})
				i = j
				continue
			}
			col, row, err := excelize.CellNameToCoordinates(strings.ReplaceAll(word, "$", ""))
			if err != nil {
				return fmt.Errorf("%w: %q is no cell reference in %q", ErrUnsupportedFormula, word, p.src)
			}
			p.toks = append(p.toks, token{kind: tokRef, text: word, row: row, col: col})
			i = j
		default:
			return fmt.Errorf("%w: %q in %q", ErrUnsupportedFormula, string(c), p.src)
		}
	}
	return nil
}

func (p *formulaParser) peek() (token, bool) {
	if p.pos < len(p.toks) {
		return p.toks[p.pos], true
	}
	return token{}, false
}

func (p *formulaParser) isOp(s string) bool {
	t, ok := p.peek()
	return ok && t.kind == tokOp && t.text == s
}

func (p *formulaParser) expect(s string) error {
	if !p.isOp(s) {
		return fmt.Errorf("%w: expected %q in %q", ErrUnsupportedFormula, s, p.src)
	}
	p.pos++
	return nil
}

// expr := unary (('+'|'-') unary)*
func (p *formulaParser) expr(sign int, terms *[]Term) error {
	if err := p.unary(sign, terms); err != nil {
		return err
	}
	for p.isOp("+") || p.isOp("-") {
		s := sign
		if p.toks[p.pos].text == "-" {
			s = -sign
		}
		p.pos++
		if err := p.unary(s, terms); err != nil {
			return err
		}
	}
	return nil
}

// unary := ('+'|'-')* primary
func (p *formulaParser) unary(sign int, terms *[]Term) error {
	for p.isOp("+") || p.isOp("-") {
		if p.toks[p.pos].text == "-" {
			sign = -sign
		}
		p.pos++
	}
	return p.primary(sign, terms)
}

// primary := ref | SUM '(' arg ((','|';') arg)* ')' | '(' expr ')'
func (p *formulaParser) primary(sign int, terms *[]Term) error {
	t, ok := p.peek()
	switch {
	case !ok:
		return fmt.Errorf("%w: unexpected end of %q", ErrUnsupportedFormula, p.src)
	case t.kind == tokRef:
		p.pos++
		if p.isOp(":") {
			return fmt.Errorf("%w: range outside SUM() in %q", ErrUnsupportedFormula, p.src)
		}
		*terms = append(*terms, Term{Row: t.row, Col: t.col, Sign: sign})
		return nil
	case t.kind == tokFunc && t.text == "SUM":
		p.pos++
		if err := p.expect("("); err != nil {
			return err
		}
		for {
			if err := p.sumArg(sign, terms); err != nil {
				return err
			}
			if p.isOp(",") || p.isOp(";") {
				p.pos++
				continue
			}
			return p.expect(")")
		}
	case t.kind == tokFunc:
		return fmt.Errorf("%w: function %s in %q", ErrUnsupportedFormula, t.text, p.src)
	case p.isOp("("):
		p.pos++
		if err := p.expr(sign, terms); err != nil {
			return err
		}
		return p.expect(")")
	default:
		return fmt.Errorf("%w: unexpected %q in %q", ErrUnsupportedFormula, t.text, p.src)
	}
}

// sumArg := ref ':' ref | expr
func (p *formulaParser) sumArg(sign int, terms *[]Term) error {
	if p.pos+2 < len(p.toks) && p.toks[p.pos].kind == tokRef && p.toks[p.pos+1].text == ":" && p.toks[p.pos+2].kind == tokRef {
		a, b := p.toks[p.pos], p.toks[p.pos+2]
		p.pos += 3
		for row := min(a.row, b.row); row <= max(a.row, b.row); row++ {
			for col := min(a.col, b.col); col <= max(a.col, b.col); col++ {
				*terms = append(*terms, Term{Row: row, Col: col, Sign: sign, FromRange: true})
			}
		}
		return nil
	}
	return p.expr(sign, terms)
}
