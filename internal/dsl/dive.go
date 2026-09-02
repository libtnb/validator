package dsl

import "strings"

// SplitDive splits an expression on a top-level standalone "dive" into the
// container expression (before it) and the element expression (after it).
// hasDive is false, with the input returned as container, when there is no
// dive. A dive that is parenthesized or carries arguments is an ordinary
// leaf and does not split. Malformed placement fails closed with a
// *ParseError: dive must be joined on both sides by && with operands, and a
// trailing dive is rejected because it would silently disable element rules.
func SplitDive(input string, isRawArg IsRawArgFunc) (container, element string, hasDive bool, err error) {
	toks, lerr := lex(input, isRawArg)
	if lerr != nil {
		return "", "", false, lerr
	}
	var depth int
	for k := range toks {
		tk := toks[k]
		switch tk.typ {
		case tLParen:
			depth++
		case tRParen:
			if depth > 0 {
				depth--
			}
		case tLeaf:
			if depth != 0 || !isDiveLeaf(tk) {
				continue
			}

			cEnd := tk.pos

			if k > 0 {
				if toks[k-1].typ != tAnd {
					return "", "", false, &ParseError{Pos: tk.pos, Msg: "'dive' must be separated by &&"}
				}
				if k < 2 || !endsValue(toks[k-2].typ) {
					return "", "", false, &ParseError{Pos: toks[k-1].pos, Msg: "dangling operator before 'dive'"}
				}
				cEnd = toks[k-1].pos
			}

			if toks[k+1].typ == tEOF {
				// trailing dive would silently disable element rules and filters; fail fast.
				return "", "", false, &ParseError{Pos: tk.pos, Msg: "'dive' must be followed by element rules"}
			}
			if toks[k+1].typ != tAnd {
				return "", "", false, &ParseError{Pos: toks[k+1].pos, Msg: "'dive' must be separated by &&"}
			}
			if k+2 >= len(toks) || !startsValue(toks[k+2].typ) {
				return "", "", false, &ParseError{Pos: toks[k+1].pos, Msg: "dangling operator after 'dive'"}
			}
			eStart := toks[k+1].pos + 2

			return strings.TrimSpace(input[:cEnd]), strings.TrimSpace(input[eStart:]), true, nil
		}
	}
	return input, "", false, nil
}

// ContainsDiveToken reports whether a standalone "dive" leaf appears at any
// nesting depth, which the validator uses to reject a second dive inside the
// element expression. Input that does not lex reports false.
func ContainsDiveToken(input string, isRawArg IsRawArgFunc) bool {
	toks, err := lex(input, isRawArg)
	if err != nil {
		return false
	}
	for k := range toks {
		if isDiveLeaf(toks[k]) {
			return true
		}
	}
	return false
}

// RemoveTopLevelLeaves drops the top-level && segments that consist of one
// bare leaf whose name, or whose trimmed source text ("min:3"), is in names,
// and re-joins the survivors with " && ". Segments under parentheses, || or
// !, and the reserved "dive" leaf, are never removed. It is lexer-driven so
// a separator inside a quoted or raw argument is not mistaken for structure;
// input that does not lex is returned unchanged.
func RemoveTopLevelLeaves(input string, names map[string]bool, isRawArg IsRawArgFunc) string {
	toks, err := lex(input, isRawArg)
	if err != nil {
		return input
	}
	var kept []string
	var depth int
	var segStart int
	var segToks []token

	flush := func(end int) {
		src := strings.TrimSpace(input[segStart:end])
		if src == "" {
			return
		}
		// 'dive' is reserved, never removed by name.
		if len(segToks) == 1 && segToks[0].typ == tLeaf && segToks[0].name != "dive" {
			if names[segToks[0].name] || names[src] {
				return
			}
		}
		kept = append(kept, src)
	}

	for k := range toks {
		t := toks[k]
		switch t.typ {
		case tAnd:
			if depth == 0 {
				flush(t.pos)
				segStart = t.pos + 2
				segToks = nil
				continue
			}
			segToks = append(segToks, t)
		case tEOF:
			flush(t.pos)
		case tLParen:
			depth++
			segToks = append(segToks, t)
		case tRParen:
			if depth > 0 {
				depth--
			}
			segToks = append(segToks, t)
		default:
			segToks = append(segToks, t)
		}
	}
	return strings.Join(kept, " && ")
}

// isDiveLeaf reports the standalone dive marker: the bare leaf "dive" with no
// arguments.
func isDiveLeaf(tk token) bool {
	return tk.typ == tLeaf && tk.name == "dive" && len(tk.args) == 0
}

func endsValue(t tokenType) bool { return t == tLeaf || t == tRParen }

func startsValue(t tokenType) bool { return t == tLeaf || t == tLParen || t == tNot }
