package parser

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

// RawStatement is a single executable unit extracted from a SQL script.
type RawStatement struct {
	Index     int    `json:"index"`
	SQL       string `json:"sql"`
	StartLine int    `json:"startLine"`
	EndLine   int    `json:"endLine"`
	IsPLSQL   bool   `json:"isPlsql"`
}

// SplitResult contains the extracted executable statements and any ignored SQL*Plus directives.
type SplitResult struct {
	Statements        []RawStatement `json:"statements"`
	SkippedDirectives []string       `json:"skippedDirectives,omitempty"`
}

var sqlPlusDirRe = regexp.MustCompile(`(?i)^(SET\s+(DEFINE|SERVEROUTPUT|FEEDBACK|ECHO|VERIFY|HEADING|LINESIZE|PAGESIZE|TIMING|TERMOUT|SQLBLANKLINES|AUTOCOMMIT|SCAN|LONG|TRIMSPOOL|TRIMOUT)\b|PROMPT\b|SPOOL\b|WHENEVER\b|EXIT\b|QUIT\b|REM(\s+|$)|REMARK(\s+|$)|DEFINE\s+|UNDEFINE\s+|COLUMN\s+|SHOW\s+ERRORS?\b)`)

type stmtMode int

const (
	modeUnknown stmtMode = iota
	modeSQL
	modePLSQL
	modeWithPLSQL
)

type blockKind int

const (
	blkBegin blockKind = iota
	blkCase
)

// SplitStatements splits a SQL / PL-SQL script into individual statements in a single O(N) pass.
// It handles:
// - Standard SQL statements terminated by ';'
// - Oracle PL/SQL blocks (BEGIN/DECLARE/CREATE PROCEDURE|FUNCTION|TRIGGER|PACKAGE|TYPE BODY) terminated by '/'
// - Oracle 12c+ WITH FUNCTION / WITH PROCEDURE queries
// - CREATE TYPE ... AS TABLE OF / VARRAY (semicolon-terminated DDL)
// - Single-quoted strings ('...'), Oracle alternative quoting (q'[...]', nq'{...}'), double-quoted identifiers ("...")
// - Line comments (--) and block comments (/* ... */), including comments preceding SQL*Plus directives
// - SQL*Plus directives (SET DEFINE OFF, PROMPT, SPOOL, etc.)
func SplitStatements(script string) SplitResult {
	script = normalizeNewlines(script)
	var result SplitResult
	n := len(script)

	i := 0
	line := 1
	atLineStart := true

	// Per-statement state (O(1) per token)
	hasTokens := false
	stmtStartByte := 0
	stmtEndByte := 0
	stmtStartLine := 0
	stmtEndLine := 0
	mode := modeUnknown
	headerWords := make([]string, 0, 8)
	parenDepth := 0

	// WITH FUNCTION / WITH PROCEDURE tracking
	withInDecl := false
	withSubprogStarted := false
	withAwaitingSubprogSemi := false
	withStack := make([]blockKind, 0, 8)
	prevWasEnd := false

	resetStmt := func() {
		hasTokens = false
		stmtStartByte = 0
		stmtEndByte = 0
		stmtStartLine = 0
		stmtEndLine = 0
		mode = modeUnknown
		headerWords = headerWords[:0]
		parenDepth = 0
		withInDecl = false
		withSubprogStarted = false
		withAwaitingSubprogSemi = false
		withStack = withStack[:0]
		prevWasEnd = false
	}

	flush := func(keepTrailingSemi bool) {
		if !hasTokens {
			resetStmt()
			return
		}
		raw := strings.TrimSpace(script[stmtStartByte:stmtEndByte])
		isPLSQL := mode == modePLSQL
		if !keepTrailingSemi && !isPLSQL && strings.HasSuffix(raw, ";") {
			raw = strings.TrimSpace(strings.TrimSuffix(raw, ";"))
		}
		if raw != "" {
			endLine := stmtEndLine
			if endLine < stmtStartLine {
				endLine = stmtStartLine
			}
			result.Statements = append(result.Statements, RawStatement{
				Index:     len(result.Statements) + 1,
				SQL:       raw,
				StartLine: stmtStartLine,
				EndLine:   endLine,
				IsPLSQL:   isPLSQL,
			})
		}
		resetStmt()
	}

	classifyModeFromHeader := func() {
		if mode != modeUnknown || len(headerWords) == 0 {
			return
		}
		w0 := headerWords[0]
		if w0 == "BEGIN" || w0 == "DECLARE" {
			mode = modePLSQL
			return
		}
		if w0 == "WITH" {
			if len(headerWords) < 2 {
				return
			}
			if headerWords[1] == "FUNCTION" || headerWords[1] == "PROCEDURE" {
				mode = modeWithPLSQL
				withInDecl = true
				withSubprogStarted = true
			} else {
				mode = modeSQL
			}
			return
		}
		if w0 == "CREATE" {
			// Skip OR REPLACE and EDITIONABLE / NONEDITIONABLE modifiers.
			idx := 1
			if idx < len(headerWords) && headerWords[idx] == "OR" {
				if idx+1 >= len(headerWords) {
					return // wait for REPLACE
				}
				if headerWords[idx+1] == "REPLACE" {
					idx += 2
				}
			}
			if idx < len(headerWords) && (headerWords[idx] == "EDITIONABLE" || headerWords[idx] == "NONEDITIONABLE") {
				idx++
			}
			if idx >= len(headerWords) {
				return // wait for object type
			}
			obj := headerWords[idx]
			switch obj {
			case "PROCEDURE", "FUNCTION", "TRIGGER", "PACKAGE":
				mode = modePLSQL
			case "TYPE":
				// CREATE TYPE BODY is PL/SQL; CREATE TYPE ... AS TABLE OF / VARRAY / OBJECT spec is DDL terminated by ';'.
				if idx+1 >= len(headerWords) {
					return // wait for next word to see if it's BODY
				}
				if headerWords[idx+1] == "BODY" {
					mode = modePLSQL
				} else {
					mode = modeSQL
				}
			default:
				mode = modeSQL
			}
			return
		}
		mode = modeSQL
	}

	recordTokenBounds := func(start, end, sLine, eLine int) {
		if !hasTokens {
			hasTokens = true
			stmtStartByte = start
			stmtStartLine = sLine
		}
		stmtEndByte = end
		stmtEndLine = eLine
	}

	resolvePendingEnd := func() {
		if !prevWasEnd {
			return
		}
		prevWasEnd = false
		if mode == modeWithPLSQL && withInDecl {
			popTop(&withStack)
			if len(withStack) == 0 {
				withAwaitingSubprogSemi = true
			}
		}
	}

	for i < n {
		// Line-start checks (only outside strings and block comments).
		if atLineStart {
			wsEnd := i
			for wsEnd < n && (script[wsEnd] == ' ' || script[wsEnd] == '\t') {
				wsEnd++
			}
			lineEnd := wsEnd
			for lineEnd < n && script[lineEnd] != '\n' {
				lineEnd++
			}
			trimmedLine := strings.TrimSpace(script[wsEnd:lineEnd])

			// Standalone "/" line terminates current statement (or is ignored if empty).
			if trimmedLine == "/" {
				flush(mode == modePLSQL)
				i = lineEnd
				if i < n && script[i] == '\n' {
					i++
					line++
				}
				atLineStart = true
				continue
			}

			// SQL*Plus directives when no significant SQL token has started yet.
			if !hasTokens && trimmedLine != "" && sqlPlusDirRe.MatchString(trimmedLine) {
				result.SkippedDirectives = append(result.SkippedDirectives, trimmedLine)
				i = lineEnd
				if i < n && script[i] == '\n' {
					i++
					line++
				}
				atLineStart = true
				continue
			}

			// Advance past leading horizontal whitespace on the line.
			i = wsEnd
			if i < n && script[i] == '\n' {
				i++
				line++
				atLineStart = true
				continue
			}
			atLineStart = false
			if i >= n {
				break
			}
		}

		ch := script[i]

		// Whitespace
		if ch == ' ' || ch == '\t' {
			i++
			continue
		}
		if ch == '\n' {
			i++
			line++
			atLineStart = true
			continue
		}

		// Line comment: -- ... \n
		if ch == '-' && i+1 < n && script[i+1] == '-' {
			i += 2
			for i < n && script[i] != '\n' {
				i++
			}
			continue
		}

		// Block comment: /* ... */
		if ch == '/' && i+1 < n && script[i+1] == '*' {
			i += 2
			for i < n {
				if script[i] == '\n' {
					line++
					i++
					continue
				}
				if script[i] == '*' && i+1 < n && script[i+1] == '/' {
					i += 2
					break
				}
				i++
			}
			continue
		}

		// Oracle alternative quoting: q'<d>...<d>' / nq'<d>...<d>'
		if endPos, endLine, ok := scanOracleQQuote(script, i, line); ok {
			resolvePendingEnd()
			recordTokenBounds(i, endPos, line, endLine)
			i = endPos
			line = endLine
			continue
		}

		// Single-quoted string
		if ch == '\'' {
			resolvePendingEnd()
			start := i
			sLine := line
			i++
			for i < n {
				if script[i] == '\n' {
					line++
					i++
					continue
				}
				if script[i] == '\'' {
					if i+1 < n && script[i+1] == '\'' {
						i += 2
						continue
					}
					i++
					break
				}
				i++
			}
			recordTokenBounds(start, i, sLine, line)
			continue
		}

		// Double-quoted identifier (with "" escape)
		if ch == '"' {
			resolvePendingEnd()
			start := i
			sLine := line
			i++
			for i < n {
				if script[i] == '\n' {
					line++
					i++
					continue
				}
				if script[i] == '"' {
					if i+1 < n && script[i+1] == '"' {
						i += 2
						continue
					}
					i++
					break
				}
				i++
			}
			recordTokenBounds(start, i, sLine, line)
			continue
		}

		// Word (keyword / identifier)
		if isIdentStart(script, i) {
			start := i
			_, size := utf8.DecodeRuneInString(script[i:])
			i += size
			for i < n && isIdentPart(script, i) {
				_, sz := utf8.DecodeRuneInString(script[i:])
				i += sz
			}
			upper := strings.ToUpper(script[start:i])
			recordTokenBounds(start, i, line, line)

			if len(headerWords) < 8 {
				headerWords = append(headerWords, upper)
				classifyModeFromHeader()
			}

			if mode == modeWithPLSQL && withInDecl {
				if prevWasEnd {
					prevWasEnd = false
					switch upper {
					case "IF", "LOOP":
						// END IF / END LOOP does not close BEGIN or CASE.
					case "CASE":
						popBlock(&withStack, blkCase)
					case "END":
						// Bare END immediately followed by another END (e.g. nested CASE ... END END;).
						popTop(&withStack)
						if len(withStack) == 0 {
							withAwaitingSubprogSemi = true
						}
						prevWasEnd = true
					case "BEGIN":
						popTop(&withStack)
						withStack = append(withStack, blkBegin)
					default:
						// END <label_or_func_name> or END <SQL keyword like ELSE/AS>; pops matching block.
						popTop(&withStack)
						if len(withStack) == 0 {
							withAwaitingSubprogSemi = true
						}
					}
				} else if !withSubprogStarted {
					if upper == "FUNCTION" || upper == "PROCEDURE" {
						withSubprogStarted = true
					} else {
						// Reached main SELECT (or CTE name) after WITH FUNCTION/PROCEDURE declarations.
						withInDecl = false
					}
				} else {
					switch upper {
					case "BEGIN":
						withStack = append(withStack, blkBegin)
					case "CASE":
						withStack = append(withStack, blkCase)
					case "END":
						prevWasEnd = true
					}
				}
			} else {
				prevWasEnd = false
			}
			continue
		}

		// Parentheses
		if ch == '(' {
			resolvePendingEnd()
			parenDepth++
			recordTokenBounds(i, i+1, line, line)
			i++
			continue
		}
		if ch == ')' {
			resolvePendingEnd()
			if parenDepth > 0 {
				parenDepth--
			}
			recordTokenBounds(i, i+1, line, line)
			i++
			continue
		}

		// Semicolon
		if ch == ';' {
			if mode == modeUnknown {
				classifyModeFromHeader()
				if mode == modeUnknown {
					mode = modeSQL
				}
			}

			if mode == modeWithPLSQL && withInDecl {
				resolvePendingEnd()
				recordTokenBounds(i, i+1, line, line)
				if withAwaitingSubprogSemi {
					withAwaitingSubprogSemi = false
					withSubprogStarted = false
				}
				i++
				continue
			}

			if mode == modePLSQL {
				recordTokenBounds(i, i+1, line, line)
				prevWasEnd = false
				i++
				continue
			}

			// Standard SQL (or outer SELECT of WITH FUNCTION) terminates at ';' when parenDepth == 0.
			if parenDepth == 0 {
				flush(false)
				i++
				continue
			}

			recordTokenBounds(i, i+1, line, line)
			prevWasEnd = false
			i++
			continue
		}

		// Any other symbol / number (e.g. +, -, ,, || after CASE ... END)
		resolvePendingEnd()
		recordTokenBounds(i, i+1, line, line)
		i++
	}

	if hasTokens {
		if mode == modeUnknown {
			classifyModeFromHeader()
		}
		flush(mode == modePLSQL)
	}

	return result
}

func popTop(stack *[]blockKind) {
	if len(*stack) > 0 {
		*stack = (*stack)[:len(*stack)-1]
	}
}

func popBlock(stack *[]blockKind, target blockKind) {
	for i := len(*stack) - 1; i >= 0; i-- {
		if (*stack)[i] == target {
			*stack = (*stack)[:i]
			return
		}
	}
	popTop(stack)
}
