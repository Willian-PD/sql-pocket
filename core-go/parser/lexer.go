package parser

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// TokenKind identifies lexical categories in SQL / PL-SQL source text.
type TokenKind int

const (
	TokWord TokenKind = iota
	TokNumber
	TokString
	TokQuotedIdent
	TokLParen
	TokRParen
	TokSemicolon
	TokSlash
	TokComma
	TokDot
	TokSymbol
)

// Token represents a single lexical unit produced by the O(N) SQL lexer.
type Token struct {
	Kind      TokenKind
	Raw       string
	Upper     string // populated only for TokWord
	Start     int
	End       int
	StartLine int
	EndLine   int
}

// Tokenize scans SQL/PL-SQL text in a single O(N) pass, skipping whitespace and comments
// (-- and /* ... */) while preserving token boundaries, quotes ('...', q'<d>...<d>', "..."),
// and exact 1-based line numbers.
func Tokenize(src string) []Token {
	n := len(src)
	tokens := make([]Token, 0, n/8+4)
	i := 0
	line := 1

	for i < n {
		ch := src[i]

		// Whitespace
		if ch == ' ' || ch == '\t' || ch == '\r' || ch == '\n' || ch == '\f' || ch == '\v' {
			if ch == '\n' {
				line++
			}
			i++
			continue
		}

		// Line comment: -- ... \n
		if ch == '-' && i+1 < n && src[i+1] == '-' {
			i += 2
			for i < n && src[i] != '\n' {
				i++
			}
			continue
		}

		// Block comment: /* ... */ (acts as whitespace token separator)
		if ch == '/' && i+1 < n && src[i+1] == '*' {
			i += 2
			for i < n {
				if src[i] == '\n' {
					line++
					i++
					continue
				}
				if src[i] == '*' && i+1 < n && src[i+1] == '/' {
					i += 2
					break
				}
				i++
			}
			continue
		}

		// Oracle alternative quoting: q'<delim>...<closeDelim>' / nq'<delim>...<closeDelim>'
		// Only triggered at a fresh token boundary (never mid-identifier like seq'...').
		if endPos, endLine, ok := scanOracleQQuote(src, i, line); ok {
			tokens = append(tokens, Token{
				Kind:      TokString,
				Raw:       src[i:endPos],
				Start:     i,
				End:       endPos,
				StartLine: line,
				EndLine:   endLine,
			})
			i = endPos
			line = endLine
			continue
		}

		// Standard single-quoted string: '...' (with '' escape)
		if ch == '\'' {
			start := i
			startLine := line
			i++
			for i < n {
				if src[i] == '\n' {
					line++
					i++
					continue
				}
				if src[i] == '\'' {
					if i+1 < n && src[i+1] == '\'' {
						i += 2
						continue
					}
					i++
					break
				}
				i++
			}
			tokens = append(tokens, Token{
				Kind:      TokString,
				Raw:       src[start:i],
				Start:     start,
				End:       i,
				StartLine: startLine,
				EndLine:   line,
			})
			continue
		}

		// Double-quoted identifier: "..." (with "" escape)
		if ch == '"' {
			start := i
			startLine := line
			i++
			for i < n {
				if src[i] == '\n' {
					line++
					i++
					continue
				}
				if src[i] == '"' {
					if i+1 < n && src[i+1] == '"' {
						i += 2
						continue
					}
					i++
					break
				}
				i++
			}
			tokens = append(tokens, Token{
				Kind:      TokQuotedIdent,
				Raw:       src[start:i],
				Start:     start,
				End:       i,
				StartLine: startLine,
				EndLine:   line,
			})
			continue
		}

		// Numeric literal
		if ch >= '0' && ch <= '9' {
			start := i
			i++
			for i < n && ((src[i] >= '0' && src[i] <= '9') || src[i] == '.') {
				i++
			}
			tokens = append(tokens, Token{
				Kind:      TokNumber,
				Raw:       src[start:i],
				Start:     start,
				End:       i,
				StartLine: line,
				EndLine:   line,
			})
			continue
		}

		// Word (SQL keyword or unquoted identifier)
		if isIdentStart(src, i) {
			start := i
			_, size := utf8.DecodeRuneInString(src[i:])
			i += size
			for i < n && isIdentPart(src, i) {
				_, sz := utf8.DecodeRuneInString(src[i:])
				i += sz
			}
			raw := src[start:i]
			tokens = append(tokens, Token{
				Kind:      TokWord,
				Raw:       raw,
				Upper:     strings.ToUpper(raw),
				Start:     start,
				End:       i,
				StartLine: line,
				EndLine:   line,
			})
			continue
		}

		// Single-character punctuation & symbols
		start := i
		var kind TokenKind
		switch ch {
		case '(':
			kind = TokLParen
		case ')':
			kind = TokRParen
		case ';':
			kind = TokSemicolon
		case '/':
			kind = TokSlash
		case ',':
			kind = TokComma
		case '.':
			kind = TokDot
		default:
			kind = TokSymbol
		}
		i++
		tokens = append(tokens, Token{
			Kind:      kind,
			Raw:       src[start:i],
			Start:     start,
			End:       i,
			StartLine: line,
			EndLine:   line,
		})
	}

	return tokens
}

// scanOracleQQuote scans Oracle q'<delim>...<closeDelim>' or nq'<delim>...<closeDelim>' literals.
// Handles multiline strings and unclosed literals at EOF without looping.
func scanOracleQQuote(src string, pos int, startLine int) (endPos int, endLine int, ok bool) {
	n := len(src)
	quotePos := -1
	if (src[pos] == 'q' || src[pos] == 'Q') && pos+2 < n && src[pos+1] == '\'' {
		quotePos = pos + 1
	} else if (src[pos] == 'n' || src[pos] == 'N') && pos+3 < n &&
		(src[pos+1] == 'q' || src[pos+1] == 'Q') && src[pos+2] == '\'' {
		quotePos = pos + 2
	}
	if quotePos < 0 || quotePos+1 >= n {
		return 0, 0, false
	}

	delim := src[quotePos+1]
	// Delimiter must be a non-whitespace single-byte printable character.
	if delim <= ' ' || delim >= 0x7F {
		return 0, 0, false
	}

	closeDelim := closingQuoteDelim(delim)
	i := quotePos + 2
	line := startLine

	for i < n {
		if src[i] == '\n' {
			line++
			i++
			continue
		}
		if src[i] == closeDelim && i+1 < n && src[i+1] == '\'' {
			return i + 2, line, true
		}
		i++
	}
	// Unclosed at EOF: consume cleanly to end of source.
	return n, line, true
}

func closingQuoteDelim(open byte) byte {
	switch open {
	case '[':
		return ']'
	case '{':
		return '}'
	case '(':
		return ')'
	case '<':
		return '>'
	default:
		return open
	}
}

func isIdentStart(src string, i int) bool {
	b := src[i]
	if (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || b == '_' {
		return true
	}
	if b >= 0x80 {
		r, _ := utf8.DecodeRuneInString(src[i:])
		return unicode.IsLetter(r)
	}
	return false
}

func isIdentPart(src string, i int) bool {
	b := src[i]
	if (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_' || b == '$' || b == '#' {
		return true
	}
	if b >= 0x80 {
		r, _ := utf8.DecodeRuneInString(src[i:])
		return unicode.IsLetter(r) || unicode.IsDigit(r)
	}
	return false
}

func isWord(tok Token, upper string) bool {
	return tok.Kind == TokWord && tok.Upper == upper
}

// CleanStatementForExecution trims leading/trailing whitespace and, for non-PL/SQL statements,
// removes a trailing semicolon so drivers like go-ora do not fail with ORA-00933/ORA-00911.
func CleanStatementForExecution(sqlText string, isPLSQL bool) string {
	s := strings.TrimSpace(sqlText)
	if !isPLSQL {
		tokens := Tokenize(s)
		if len(tokens) > 0 && tokens[len(tokens)-1].Kind == TokSemicolon {
			s = strings.TrimSpace(s[:tokens[len(tokens)-1].Start])
		}
	}
	return s
}

// StandaloneTCLAction returns "COMMIT" or "ROLLBACK" if sqlText is a standalone transaction-ending
// COMMIT [WORK] or ROLLBACK [WORK] statement (ignoring leading/trailing comments and semicolon).
// Returns ("", false) for SAVEPOINT, ROLLBACK TO [SAVEPOINT], or any other statement.
func StandaloneTCLAction(sqlText string) (string, bool) {
	tokens := Tokenize(sqlText)
	if len(tokens) > 0 && tokens[len(tokens)-1].Kind == TokSemicolon {
		tokens = tokens[:len(tokens)-1]
	}
	if len(tokens) == 0 {
		return "", false
	}
	if isWord(tokens[0], "COMMIT") {
		if len(tokens) == 1 || (len(tokens) == 2 && isWord(tokens[1], "WORK")) {
			return "COMMIT", true
		}
		return "", false
	}
	if isWord(tokens[0], "ROLLBACK") {
		if len(tokens) == 1 || (len(tokens) == 2 && isWord(tokens[1], "WORK")) {
			return "ROLLBACK", true
		}
		return "", false
	}
	return "", false
}

// LooksLikeQuery reports whether sqlText produces a result set in Oracle / SQL
// (SELECT, WITH ... SELECT, or parenthesized (SELECT ...)), excluding EXPLAIN PLAN and SHOW.
func LooksLikeQuery(sqlText string) bool {
	tokens := Tokenize(sqlText)
	i := 0
	for i < len(tokens) && tokens[i].Kind == TokLParen {
		i++
	}
	if i >= len(tokens) {
		return false
	}
	return isWord(tokens[i], "SELECT") || isWord(tokens[i], "WITH")
}
