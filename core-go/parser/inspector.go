package parser

import (
	"fmt"
	"path/filepath"
	"strings"
)

type StatementKind string

const (
	KindRead        StatementKind = "READ"
	KindDML         StatementKind = "DML"
	KindDDL         StatementKind = "DDL"
	KindPLSQL       StatementKind = "PLSQL"
	KindTCL         StatementKind = "TCL"
	KindSession     StatementKind = "SESSION"
	KindSQLPlusExec StatementKind = "SQLPLUS_EXEC"
	KindUnknown     StatementKind = "UNKNOWN"
)

// TCLAction distinguishes transaction-ending TCL (COMMIT/ROLLBACK) from SAVEPOINT operations.
type TCLAction string

const (
	TCLNone               TCLAction = ""
	TCLCommit             TCLAction = "COMMIT"
	TCLRollback           TCLAction = "ROLLBACK"
	TCLSavepoint          TCLAction = "SAVEPOINT"
	TCLRollbackToSavepoint TCLAction = "ROLLBACK_TO_SAVEPOINT"
)

type RiskLevel string

const (
	RiskLow    RiskLevel = "LOW"
	RiskMedium RiskLevel = "MEDIUM"
	RiskHigh   RiskLevel = "HIGH"
)

type InspectedStatement struct {
	RawStatement
	Kind         StatementKind `json:"kind"`
	TCLAction    TCLAction     `json:"tclAction,omitempty"`
	Risk         RiskLevel     `json:"risk"`
	Executable   bool          `json:"executable"`
	HasForUpdate bool          `json:"hasForUpdate,omitempty"`
	Warnings     []string      `json:"warnings,omitempty"`
}

type InspectionReport struct {
	Filename          string               `json:"filename"`
	Extension         string               `json:"extension"`
	Encoding          string               `json:"encoding"`
	IsBinary          bool                 `json:"isBinary"`
	IsSQL             bool                 `json:"isSql"`
	Confidence        float64              `json:"confidence"`
	Reason            string               `json:"reason,omitempty"`
	HighestRisk       RiskLevel            `json:"highestRisk"`
	Statements        []InspectedStatement `json:"statements"`
	SkippedDirectives []string             `json:"skippedDirectives,omitempty"`
}

var ddlObjectTypes = map[string]bool{
	"TABLE": true, "VIEW": true, "INDEX": true, "SEQUENCE": true, "SYNONYM": true,
	"USER": true, "ROLE": true, "PROCEDURE": true, "FUNCTION": true, "PACKAGE": true,
	"TRIGGER": true, "TYPE": true, "TABLESPACE": true, "DATABASE": true, "SCHEMA": true,
	"DIRECTORY": true, "PROFILE": true, "CONTEXT": true, "CLUSTER": true, "DIMENSION": true,
	"LIBRARY": true, "OPERATOR": true, "INDEXTYPE": true, "EDITION": true, "RESTORE": true,
	"PLUGGABLE": true, "SYSTEM": true, "SESSION": true, "MATERIALIZED": true,
}

var ddlCreateModifiers = map[string]bool{
	"OR": true, "REPLACE": true, "GLOBAL": true, "PRIVATE": true, "TEMPORARY": true,
	"UNIQUE": true, "BITMAP": true, "PUBLIC": true, "FORCE": true, "NOFORCE": true,
	"MATERIALIZED": true, "EDITIONABLE": true, "NONEDITIONABLE": true, "SHARING": true,
	"SHARED": true, "MULTIVALUE": true,
}

var ddlDropModifiers = map[string]bool{
	"PUBLIC": true, "MATERIALIZED": true,
}

var alterDropTargets = map[string]bool{
	"COLUMN": true, "PARTITION": true, "SUBPARTITION": true, "CONSTRAINT": true,
	"PRIMARY": true, "UNIQUE": true,
}

// InspectFile decodes a .sql or .txt file (bounded by DefaultMaxInspectBytes), determines whether
// it contains valid SQL, splits it into statements, and classifies risk/warnings for each statement.
func InspectFile(raw []byte, filename string) InspectionReport {
	return InspectFileWithLimit(raw, filename, DefaultMaxInspectBytes)
}

// InspectFileWithLimit works like InspectFile with a custom maximum byte size limit.
func InspectFileWithLimit(raw []byte, filename string, maxBytes int) InspectionReport {
	ext := strings.ToLower(filepath.Ext(filename))
	report := InspectionReport{
		Filename:    filename,
		Extension:   ext,
		HighestRisk: RiskLow,
	}

	// Enforce size limit BEFORE DecodeText to prevent large allocations.
	if maxBytes > 0 && len(raw) > maxBytes {
		report.IsSQL = false
		report.Reason = fmt.Sprintf("Arquivo excede o limite máximo permitido (%d bytes).", maxBytes)
		return report
	}

	text, encoding, isBinary := DecodeText(raw)
	report.Encoding = encoding
	report.IsBinary = isBinary

	if isBinary {
		report.IsSQL = false
		report.Reason = "Arquivo binário detectado (não é texto SQL)."
		return report
	}

	if strings.TrimSpace(text) == "" {
		report.IsSQL = false
		report.Reason = "Arquivo vazio."
		return report
	}

	split := SplitStatements(text)
	report.SkippedDirectives = split.SkippedDirectives

	if len(split.Statements) == 0 {
		report.IsSQL = false
		report.Reason = "Nenhum comando SQL executável encontrado."
		return report
	}

	validCount := 0
	for _, st := range split.Statements {
		inspected := classifyStatement(st)
		if inspected.Kind != KindUnknown {
			validCount++
		}
		if riskRank(inspected.Risk) > riskRank(report.HighestRisk) {
			report.HighestRisk = inspected.Risk
		}
		report.Statements = append(report.Statements, inspected)
	}

	ratio := float64(validCount) / float64(len(split.Statements))
	report.Confidence = ratio

	if validCount > 0 && ratio >= 0.5 {
		report.IsSQL = true
		if ext == ".txt" || ext == "" {
			report.Reason = "Conteúdo SQL válido identificado automaticamente em arquivo texto."
		}
	} else {
		report.IsSQL = false
		report.Reason = "O conteúdo não parece ser um script SQL válido."
	}

	return report
}

func classifyStatement(st RawStatement) InspectedStatement {
	tokens := Tokenize(st.SQL)
	res := InspectedStatement{
		RawStatement: st,
		Kind:         KindUnknown,
		Risk:         RiskMedium,
		Executable:   true,
	}
	if len(tokens) == 0 {
		res.Risk = RiskLow
		return res
	}

	// 1. SQL*Plus EXEC / EXECUTE shorthand (non-executable directly via go-ora).
	if isWord(tokens[0], "EXEC") || isWord(tokens[0], "EXECUTE") {
		if len(tokens) >= 2 && isValidTargetToken(tokens[1]) {
			res.Kind = KindSQLPlusExec
			res.Risk = RiskMedium
			res.Executable = false
			res.Warnings = append(res.Warnings, "EXEC/EXECUTE é um atalho do SQL*Plus não executado diretamente pelo Oracle; reescreva como BEGIN ...; END; /")
			return res
		}
	}

	// 2. PL/SQL blocks (BEGIN / DECLARE / CREATE ... PROCEDURE|FUNCTION|TRIGGER|PACKAGE|TYPE BODY)
	if isPLSQLStatement(st, tokens) {
		res.Kind = KindPLSQL
		res.Risk = RiskMedium
		res.Warnings = append(res.Warnings, "Bloco PL/SQL: verifique efeitos colaterais antes de confirmar.")
		inspectPLSQLBody(tokens, &res)
		return res
	}

	// 3. SELECT / WITH / parenthesized (SELECT ...)
	if isSelectOrWithQuery(tokens) {
		res.Kind = KindRead
		res.Risk = RiskLow
		if hasTopLevelForUpdate(tokens) {
			res.HasForUpdate = true
			res.Risk = RiskMedium
			res.Warnings = append(res.Warnings, "SELECT ... FOR UPDATE adquire locks exclusivos até COMMIT ou ROLLBACK.")
		}
		return res
	}

	// 4. EXPLAIN PLAN
	if len(tokens) >= 2 && isWord(tokens[0], "EXPLAIN") && isWord(tokens[1], "PLAN") {
		res.Kind = KindSession
		res.Risk = RiskLow
		return res
	}

	// 5. ALTER SESSION
	if len(tokens) >= 3 && isWord(tokens[0], "ALTER") && isWord(tokens[1], "SESSION") {
		res.Kind = KindSession
		res.Risk = RiskLow
		return res
	}

	// 6. TCL (COMMIT, ROLLBACK, SAVEPOINT, ROLLBACK TO SAVEPOINT)
	if action, ok := classifyTCL(tokens); ok {
		res.Kind = KindTCL
		res.TCLAction = action
		res.Risk = RiskLow
		return res
	}

	// 7. DML (INSERT, UPDATE, DELETE, MERGE)
	if classifyDML(tokens, &res) {
		return res
	}

	// 8. DDL (CREATE, ALTER, DROP, TRUNCATE, PURGE, GRANT, REVOKE, COMMENT, RENAME)
	if classifyDDL(tokens, &res) {
		return res
	}

	// 9. CALL proc(...)
	if len(tokens) >= 2 && isWord(tokens[0], "CALL") && isValidTargetToken(tokens[1]) {
		res.Kind = KindPLSQL
		res.Risk = RiskMedium
		res.Warnings = append(res.Warnings, "Chamada de rotina (CALL): verifique efeitos colaterais antes de confirmar.")
		return res
	}

	// Unrecognized statement: never silently RiskLow.
	res.Kind = KindUnknown
	res.Risk = RiskMedium
	res.Warnings = append(res.Warnings, "Comando não reconhecido pelo analisador SQL — revise manualmente antes de executar.")
	return res
}

func isPLSQLStatement(st RawStatement, tokens []Token) bool {
	if len(tokens) == 0 {
		return false
	}
	if isWord(tokens[0], "BEGIN") || isWord(tokens[0], "DECLARE") {
		// Require syntactic PL/SQL structure (END keyword and at least one ';') to reject English prose.
		hasEnd := false
		hasSemi := false
		for _, tok := range tokens[1:] {
			if isWord(tok, "END") {
				hasEnd = true
			}
			if tok.Kind == TokSemicolon {
				hasSemi = true
			}
		}
		return hasEnd && hasSemi
	}
	if st.IsPLSQL && isWord(tokens[0], "CREATE") {
		return true
	}
	if isWord(tokens[0], "CREATE") {
		idx := 1
		if idx+1 < len(tokens) && isWord(tokens[idx], "OR") && isWord(tokens[idx+1], "REPLACE") {
			idx += 2
		}
		if idx < len(tokens) && (isWord(tokens[idx], "EDITIONABLE") || isWord(tokens[idx], "NONEDITIONABLE")) {
			idx++
		}
		if idx < len(tokens) {
			switch tokens[idx].Upper {
			case "PROCEDURE", "FUNCTION", "TRIGGER", "PACKAGE":
				return tokens[idx].Kind == TokWord
			case "TYPE":
				return tokens[idx].Kind == TokWord && idx+1 < len(tokens) && isWord(tokens[idx+1], "BODY")
			}
		}
	}
	return false
}

func inspectPLSQLBody(tokens []Token, res *InspectedStatement) {
	hasDynSQL := false
	hasEmbeddedTCL := false
	hasDestructiveDDL := false
	hasUnsafeUpdate := false
	hasUnsafeDelete := false

	// Scan token stream for EXECUTE IMMEDIATE / DBMS_SQL across any whitespace/comments.
	for i := 0; i < len(tokens); i++ {
		if isWord(tokens[i], "EXECUTE") && i+1 < len(tokens) && isWord(tokens[i+1], "IMMEDIATE") {
			hasDynSQL = true
		}
		if isWord(tokens[i], "DBMS_SQL") {
			hasDynSQL = true
		}
	}

	// Split inner statements by ';' and inspect each sub-statement.
	start := 0
	for i := 0; i <= len(tokens); i++ {
		if i < len(tokens) && tokens[i].Kind != TokSemicolon {
			continue
		}
		sub := trimPLSQLPrefixes(tokens[start:i])
		start = i + 1
		if len(sub) == 0 {
			continue
		}
		switch {
		case isWord(sub[0], "UPDATE") && hasTopLevelWord(sub, "SET"):
			if !hasTopLevelWhere(sub) {
				hasUnsafeUpdate = true
			}
		case isWord(sub[0], "DELETE") && len(sub) >= 2:
			if !hasTopLevelWhere(sub) {
				hasUnsafeDelete = true
			}
		case isWord(sub[0], "DROP") || isWord(sub[0], "TRUNCATE"):
			hasDestructiveDDL = true
		case isWord(sub[0], "COMMIT"):
			hasEmbeddedTCL = true
		case isWord(sub[0], "ROLLBACK"):
			if action, ok := classifyTCL(sub); ok && action == TCLRollback {
				hasEmbeddedTCL = true
			}
		}
	}

	if hasDynSQL {
		res.Risk = RiskHigh
		res.Warnings = append(res.Warnings, "Contém SQL dinâmico (EXECUTE IMMEDIATE / DBMS_SQL).")
	}
	if hasUnsafeUpdate {
		res.Risk = RiskHigh
		res.Warnings = append(res.Warnings, "Bloco PL/SQL contém UPDATE sem cláusula WHERE.")
	}
	if hasUnsafeDelete {
		res.Risk = RiskHigh
		res.Warnings = append(res.Warnings, "Bloco PL/SQL contém DELETE sem cláusula WHERE.")
	}
	if hasDestructiveDDL {
		res.Risk = RiskHigh
		res.Warnings = append(res.Warnings, "Bloco PL/SQL contém comando destrutivo (DROP/TRUNCATE).")
	}
	if hasEmbeddedTCL {
		res.Risk = RiskHigh
		res.Warnings = append(res.Warnings, "Bloco PL/SQL contém COMMIT/ROLLBACK interno — pode efetivar ou reverter alterações fora do controle da sessão.")
	}
}

// trimPLSQLPrefixes strips leading PL/SQL headers, labels (<<lbl>> / <<"LBL">>),
// control keywords (BEGIN, THEN, ELSE, LOOP, EXCEPTION, DECLARE/CREATE/PROCEDURE/FUNCTION/TRIGGER ... BEGIN),
// and FORALL clauses before an embedded DML/TCL statement.
func trimPLSQLPrefixes(sub []Token) []Token {
	for len(sub) > 0 {
		// Strip PL/SQL labels: <<ident>> or <<"IDENT">>
		if len(sub) >= 5 &&
			sub[0].Kind == TokSymbol && sub[0].Raw == "<" &&
			sub[1].Kind == TokSymbol && sub[1].Raw == "<" &&
			(sub[2].Kind == TokWord || sub[2].Kind == TokQuotedIdent) &&
			sub[3].Kind == TokSymbol && sub[3].Raw == ">" &&
			sub[4].Kind == TokSymbol && sub[4].Raw == ">" {
			sub = sub[5:]
			continue
		}

		if isWord(sub[0], "BEGIN") || isWord(sub[0], "ELSE") || isWord(sub[0], "LOOP") || isWord(sub[0], "THEN") || isWord(sub[0], "EXCEPTION") {
			sub = sub[1:]
			continue
		}

		// Jump past DECLARE / CREATE / PROCEDURE / FUNCTION / TRIGGER header up to its BEGIN.
		if isWord(sub[0], "DECLARE") || isWord(sub[0], "CREATE") || isWord(sub[0], "PROCEDURE") || isWord(sub[0], "FUNCTION") || isWord(sub[0], "TRIGGER") {
			found := -1
			depth := 0
			for i := 1; i < len(sub); i++ {
				if sub[i].Kind == TokLParen {
					depth++
				} else if sub[i].Kind == TokRParen && depth > 0 {
					depth--
				} else if depth == 0 && isWord(sub[i], "BEGIN") {
					found = i
					break
				}
			}
			if found >= 0 {
				sub = sub[found+1:]
				continue
			}
		}

		// Jump past FORALL <idx> IN ... [SAVE EXCEPTIONS] to the top-level DML keyword.
		if isWord(sub[0], "FORALL") {
			found := -1
			depth := 0
			for i := 1; i < len(sub); i++ {
				if sub[i].Kind == TokLParen {
					depth++
				} else if sub[i].Kind == TokRParen && depth > 0 {
					depth--
				} else if depth == 0 && (isWord(sub[i], "INSERT") || isWord(sub[i], "UPDATE") || isWord(sub[i], "DELETE") || isWord(sub[i], "MERGE")) {
					found = i
					break
				}
			}
			if found >= 0 {
				sub = sub[found:]
				continue
			}
		}

		// Jump past IF ... THEN or WHEN ... THEN or FOR ... LOOP leading into an embedded statement.
		if isWord(sub[0], "IF") || isWord(sub[0], "ELSIF") || isWord(sub[0], "WHEN") {
			found := -1
			for i := 1; i < len(sub); i++ {
				if isWord(sub[i], "THEN") {
					found = i
					break
				}
			}
			if found >= 0 {
				sub = sub[found+1:]
				continue
			}
		}
		if isWord(sub[0], "FOR") || isWord(sub[0], "WHILE") {
			found := -1
			for i := 1; i < len(sub); i++ {
				if isWord(sub[i], "LOOP") {
					found = i
					break
				}
			}
			if found >= 0 {
				sub = sub[found+1:]
				continue
			}
		}
		break
	}
	return sub
}

func isSelectOrWithQuery(tokens []Token) bool {
	// Skip leading parentheses: e.g. (SELECT 1 FROM dual) UNION (SELECT 2 FROM dual)
	i := 0
	for i < len(tokens) && tokens[i].Kind == TokLParen {
		i++
	}
	if i >= len(tokens) {
		return false
	}

	if isWord(tokens[i], "WITH") {
		return isValidWithQuery(tokens[i:])
	}

	if !isWord(tokens[i], "SELECT") {
		return false
	}
	if i+1 >= len(tokens) {
		return false
	}

	// Reject obvious prose punctuation right after SELECT (e.g. "Select: ...").
	if tokens[i+1].Kind == TokSymbol && tokens[i+1].Raw == ":" {
		return false
	}

	// Case 1: has FROM followed by a valid target (covers Oracle SELECT ... FROM dual / tables / subqueries).
	for j := i + 1; j < len(tokens); j++ {
		if isWord(tokens[j], "FROM") && j+1 < len(tokens) {
			next := tokens[j+1]
			if next.Kind == TokWord || next.Kind == TokQuotedIdent || next.Kind == TokLParen {
				// Guard against English prose containing "from" (e.g. "Select a restaurant from the list."):
				// Check that the select-list between SELECT and FROM looks like SQL expressions, not 3+ bare prose words in a row.
				if !looksLikeProseSequence(tokens[i+1 : j]) {
					return true
				}
			}
		}
	}

	// Case 2: SELECT without FROM (e.g. Postgres/MySQL: SELECT 1, SELECT NOW(), SELECT 'ok', SELECT 1 + 1).
	rest := tokens[i+1:]
	if len(rest) == 1 && (rest[0].Kind == TokNumber || rest[0].Kind == TokString) {
		return true
	}
	// Function call like SELECT NOW() or SELECT version()
	if len(rest) >= 3 && rest[0].Kind == TokWord && rest[1].Kind == TokLParen {
		return !looksLikeProseSequence(rest)
	}
	return false
}

// looksLikeProseSequence returns true if tokens contain 3+ consecutive bare words that are not
// SQL aliases/keywords, or sentence-ending punctuation like '.' followed by EOF.
func looksLikeProseSequence(tokens []Token) bool {
	if len(tokens) == 0 {
		return true
	}
	// Trailing period (like "for tonight.") is prose, never valid SQL.
	if tokens[len(tokens)-1].Kind == TokDot {
		return true
	}
	consecWords := 0
	for _, tok := range tokens {
		if tok.Kind == TokWord {
			// Common multi-word SQL clause connectors allowed adjacent to identifiers.
			switch tok.Upper {
			case "DISTINCT", "ALL", "UNIQUE", "AS", "CASE", "WHEN", "THEN", "ELSE", "END", "NULL", "NOT", "AND", "OR", "OVER", "PARTITION", "BY", "ORDER", "ASC", "DESC", "NULLS", "FIRST", "LAST", "CAST":
				consecWords = 0
				continue
			}
			consecWords++
			if consecWords >= 3 {
				return true
			}
		} else {
			consecWords = 0
		}
	}
	return false
}

func classifyTCL(tokens []Token) (TCLAction, bool) {
	if len(tokens) == 0 {
		return TCLNone, false
	}
	if isWord(tokens[0], "COMMIT") {
		if len(tokens) == 1 {
			return TCLCommit, true
		}
		if isWord(tokens[1], "WORK") || isWord(tokens[1], "COMMENT") || isWord(tokens[1], "WRITE") || isWord(tokens[1], "FORCE") {
			return TCLCommit, true
		}
		return TCLNone, false
	}
	if isWord(tokens[0], "SAVEPOINT") {
		if len(tokens) == 2 && (tokens[1].Kind == TokWord || tokens[1].Kind == TokQuotedIdent) {
			return TCLSavepoint, true
		}
		return TCLNone, false
	}
	if isWord(tokens[0], "ROLLBACK") {
		if len(tokens) == 1 {
			return TCLRollback, true
		}
		idx := 1
		if isWord(tokens[idx], "WORK") {
			idx++
			if idx >= len(tokens) {
				return TCLRollback, true
			}
		}
		if isWord(tokens[idx], "TO") {
			// ROLLBACK [WORK] TO [SAVEPOINT] <name>
			if idx+1 < len(tokens) {
				return TCLRollbackToSavepoint, true
			}
			return TCLNone, false
		}
		if isWord(tokens[idx], "FORCE") {
			return TCLRollback, true
		}
		return TCLNone, false
	}
	return TCLNone, false
}

func classifyDML(tokens []Token, res *InspectedStatement) bool {
	if len(tokens) < 2 {
		return false
	}
	switch {
	case isWord(tokens[0], "INSERT"):
		if isWord(tokens[1], "INTO") || isWord(tokens[1], "ALL") || isWord(tokens[1], "FIRST") {
			res.Kind = KindDML
			res.Risk = RiskMedium
			return true
		}
	case isWord(tokens[0], "UPDATE"):
		// Reject trailing prose period and require valid target + top-level SET <col_or_tuple> = ...
		if tokens[len(tokens)-1].Kind == TokDot || !isValidTargetToken(tokens[1]) {
			return false
		}
		setIdx := indexTopLevelWord(tokens[2:], "SET")
		if setIdx < 0 || !hasValidSetAssignment(tokens[2+setIdx+1:]) {
			return false
		}
		res.Kind = KindDML
		res.Risk = RiskMedium
		if !hasTopLevelWhere(tokens) {
			res.Risk = RiskHigh
			res.Warnings = append(res.Warnings, "UPDATE sem cláusula WHERE no nível principal — pode alterar todas as linhas da tabela.")
		}
		return true
	case isWord(tokens[0], "DELETE"):
		// Oracle allows both "DELETE FROM tbl ..." and "DELETE tbl ...".
		targetIdx := 1
		hasFrom := false
		if isWord(tokens[1], "FROM") {
			hasFrom = true
			targetIdx = 2
		}
		if targetIdx >= len(tokens) || !isValidTargetToken(tokens[targetIdx]) {
			return false
		}
		// When FROM is omitted, guard against English prose like "Delete this file right now."
		if !hasFrom && !isValidDeleteWithoutFrom(tokens[targetIdx:]) {
			return false
		}
		res.Kind = KindDML
		res.Risk = RiskMedium
		if !hasTopLevelWhere(tokens) {
			res.Risk = RiskHigh
			res.Warnings = append(res.Warnings, "DELETE sem cláusula WHERE no nível principal — pode apagar todas as linhas da tabela.")
		}
		return true
	case isWord(tokens[0], "MERGE"):
		if isWord(tokens[1], "INTO") {
			res.Kind = KindDML
			res.Risk = RiskMedium
			return true
		}
	}
	return false
}

// isValidDeleteWithoutFrom validates Oracle "DELETE [schema.]table [alias] [WHERE ...]"
// while rejecting English prose like "Delete this file right now.".
func isValidDeleteWithoutFrom(afterDelete []Token) bool {
	if len(afterDelete) == 0 {
		return false
	}
	if afterDelete[len(afterDelete)-1].Kind == TokDot {
		return false
	}
	// Consume target: ident | schema.ident | (subquery)
	i := 0
	if afterDelete[i].Kind == TokLParen {
		depth := 1
		i++
		for i < len(afterDelete) && depth > 0 {
			if afterDelete[i].Kind == TokLParen {
				depth++
			} else if afterDelete[i].Kind == TokRParen {
				depth--
			}
			i++
		}
	} else {
		i++
		if i+1 < len(afterDelete) && afterDelete[i].Kind == TokDot && (afterDelete[i+1].Kind == TokWord || afterDelete[i+1].Kind == TokQuotedIdent) {
			i += 2
		}
	}
	if i >= len(afterDelete) {
		return true // bare "DELETE pedidos"
	}
	// Optional single alias before WHERE / RETURNING / PARTITION
	if isWord(afterDelete[i], "WHERE") || isWord(afterDelete[i], "RETURNING") || isWord(afterDelete[i], "PARTITION") || isWord(afterDelete[i], "SUBPARTITION") {
		return true
	}
	if (afterDelete[i].Kind == TokWord || afterDelete[i].Kind == TokQuotedIdent) && i+1 < len(afterDelete) {
		if isWord(afterDelete[i+1], "WHERE") || isWord(afterDelete[i+1], "RETURNING") {
			return true
		}
	}
	return false
}

func classifyDDL(tokens []Token, res *InspectedStatement) bool {
	if len(tokens) < 2 {
		return false
	}
	switch {
	case isWord(tokens[0], "CREATE"):
		idx := 1
		for idx < len(tokens) && tokens[idx].Kind == TokWord && ddlCreateModifiers[tokens[idx].Upper] {
			idx++
		}
		if idx < len(tokens) && tokens[idx].Kind == TokWord && ddlObjectTypes[tokens[idx].Upper] {
			res.Kind = KindDDL
			res.Risk = RiskMedium
			res.Warnings = append(res.Warnings, "Comando DDL faz COMMIT implícito no Oracle.")
			return true
		}
	case isWord(tokens[0], "DROP"):
		idx := 1
		for idx < len(tokens) && tokens[idx].Kind == TokWord && ddlDropModifiers[tokens[idx].Upper] {
			idx++
		}
		if idx < len(tokens) && tokens[idx].Kind == TokWord && ddlObjectTypes[tokens[idx].Upper] {
			res.Kind = KindDDL
			res.Risk = RiskHigh
			res.Warnings = append(res.Warnings, "Comando destrutivo (DROP) — faz COMMIT implícito no Oracle e não pode ser revertido.")
			return true
		}
	case isWord(tokens[0], "TRUNCATE"):
		if isWord(tokens[1], "TABLE") || isWord(tokens[1], "CLUSTER") {
			res.Kind = KindDDL
			res.Risk = RiskHigh
			res.Warnings = append(res.Warnings, "Comando destrutivo (TRUNCATE) — faz COMMIT implícito no Oracle e não pode ser revertido.")
			return true
		}
	case isWord(tokens[0], "PURGE"):
		if isWord(tokens[1], "TABLE") || isWord(tokens[1], "INDEX") || isWord(tokens[1], "RECYCLEBIN") || isWord(tokens[1], "DBA_RECYCLEBIN") || isWord(tokens[1], "TABLESPACE") {
			res.Kind = KindDDL
			res.Risk = RiskHigh
			res.Warnings = append(res.Warnings, "Comando destrutivo (PURGE) — remove dados permanentemente da lixeira do Oracle.")
			return true
		}
	case isWord(tokens[0], "ALTER"):
		if tokens[1].Kind == TokWord && ddlObjectTypes[tokens[1].Upper] {
			res.Kind = KindDDL
			if isAlterTableDrop(tokens) {
				res.Risk = RiskHigh
				res.Warnings = append(res.Warnings, "ALTER TABLE ... DROP é destrutivo e faz COMMIT implícito no Oracle.")
			} else {
				res.Risk = RiskMedium
				res.Warnings = append(res.Warnings, "Comando DDL faz COMMIT implícito no Oracle.")
			}
			return true
		}
	case isWord(tokens[0], "GRANT"):
		if hasTopLevelWord(tokens[1:], "TO") {
			res.Kind = KindDDL
			res.Risk = RiskMedium
			res.Warnings = append(res.Warnings, "Comando DDL (GRANT) faz COMMIT implícito no Oracle.")
			return true
		}
	case isWord(tokens[0], "REVOKE"):
		if hasTopLevelWord(tokens[1:], "FROM") {
			res.Kind = KindDDL
			res.Risk = RiskMedium
			res.Warnings = append(res.Warnings, "Comando DDL (REVOKE) faz COMMIT implícito no Oracle.")
			return true
		}
	case isWord(tokens[0], "COMMENT"):
		if isWord(tokens[1], "ON") {
			res.Kind = KindDDL
			res.Risk = RiskMedium
			res.Warnings = append(res.Warnings, "Comando DDL (COMMENT ON) faz COMMIT implícito no Oracle.")
			return true
		}
	case isWord(tokens[0], "RENAME"):
		if len(tokens) >= 4 && isWord(tokens[2], "TO") {
			res.Kind = KindDDL
			res.Risk = RiskMedium
			res.Warnings = append(res.Warnings, "Comando DDL (RENAME) faz COMMIT implícito no Oracle.")
			return true
		}
	}
	return false
}

func isAlterTableDrop(tokens []Token) bool {
	if len(tokens) < 4 || !isWord(tokens[1], "TABLE") {
		return false
	}
	depth := 0
	for i := 2; i < len(tokens); i++ {
		switch tokens[i].Kind {
		case TokLParen:
			depth++
		case TokRParen:
			if depth > 0 {
				depth--
			}
		case TokWord:
			if depth == 0 && tokens[i].Upper == "DROP" && i+1 < len(tokens) {
				next := tokens[i+1]
				if (next.Kind == TokWord && alterDropTargets[next.Upper]) || next.Kind == TokLParen {
					return true
				}
			}
		}
	}
	return false
}

// hasTopLevelWhere returns true only when a WHERE keyword appears at parenDepth == 0
// outside strings, comments, and quoted identifiers.
func hasTopLevelWhere(tokens []Token) bool {
	return hasTopLevelWord(tokens, "WHERE")
}

func hasTopLevelWord(tokens []Token, word string) bool {
	return indexTopLevelWord(tokens, word) >= 0
}

func indexTopLevelWord(tokens []Token, word string) int {
	depth := 0
	for i, tok := range tokens {
		switch tok.Kind {
		case TokLParen:
			depth++
		case TokRParen:
			if depth > 0 {
				depth--
			}
		case TokWord:
			if depth == 0 && tok.Upper == word {
				return i
			}
		}
	}
	return -1
}

// isValidWithQuery validates SQL CTE syntax ("WITH [RECURSIVE] name [(cols)] AS (...) SELECT ...")
// or Oracle 12c+ "WITH FUNCTION|PROCEDURE ... SELECT ...", rejecting English prose like
// "With this change, please select a new date.".
func isValidWithQuery(tokens []Token) bool {
	if len(tokens) < 4 || !isWord(tokens[0], "WITH") {
		return false
	}
	if tokens[len(tokens)-1].Kind == TokDot {
		return false
	}
	hasSelect := false
	for j := 1; j < len(tokens); j++ {
		if isWord(tokens[j], "SELECT") {
			hasSelect = true
			break
		}
	}
	if !hasSelect {
		return false
	}
	// Oracle 12c+ WITH FUNCTION / WITH PROCEDURE
	if isWord(tokens[1], "FUNCTION") || isWord(tokens[1], "PROCEDURE") {
		return true
	}
	// Standard CTE: WITH [RECURSIVE] <cte_name> [(col1, col2)] AS (
	idx := 1
	if isWord(tokens[idx], "RECURSIVE") {
		idx++
	}
	if idx >= len(tokens) || (tokens[idx].Kind != TokWord && tokens[idx].Kind != TokQuotedIdent) {
		return false
	}
	idx++
	if idx < len(tokens) && tokens[idx].Kind == TokLParen {
		depth := 1
		idx++
		for idx < len(tokens) && depth > 0 {
			if tokens[idx].Kind == TokLParen {
				depth++
			} else if tokens[idx].Kind == TokRParen {
				depth--
			}
			idx++
		}
		if depth != 0 {
			return false
		}
	}
	return idx+1 < len(tokens) && isWord(tokens[idx], "AS") && tokens[idx+1].Kind == TokLParen
}

// hasValidSetAssignment verifies that tokens after SET start with an assignment:
// - col = expr
// - alias.col = expr (or schema.table.col = expr)
// - (col1, col2) = (SELECT ...)
func hasValidSetAssignment(afterSet []Token) bool {
	if len(afterSet) < 3 {
		return false
	}
	i := 0
	if afterSet[0].Kind == TokLParen {
		depth := 1
		i = 1
		for i < len(afterSet) && depth > 0 {
			if afterSet[i].Kind == TokLParen {
				depth++
			} else if afterSet[i].Kind == TokRParen {
				depth--
			}
			i++
		}
		if depth != 0 {
			return false
		}
	} else if afterSet[0].Kind == TokWord || afterSet[0].Kind == TokQuotedIdent {
		i = 1
		for i+1 < len(afterSet) && afterSet[i].Kind == TokDot &&
			(afterSet[i+1].Kind == TokWord || afterSet[i+1].Kind == TokQuotedIdent) {
			i += 2
		}
	} else {
		return false
	}
	return i < len(afterSet) && afterSet[i].Kind == TokSymbol && afterSet[i].Raw == "="
}

func hasTopLevelForUpdate(tokens []Token) bool {
	depth := 0
	for i := 0; i < len(tokens); i++ {
		switch tokens[i].Kind {
		case TokLParen:
			depth++
		case TokRParen:
			if depth > 0 {
				depth--
			}
		case TokWord:
			if depth == 0 && tokens[i].Upper == "FOR" && i+1 < len(tokens) && isWord(tokens[i+1], "UPDATE") {
				return true
			}
		}
	}
	return false
}

func isValidTargetToken(tok Token) bool {
	return tok.Kind == TokWord || tok.Kind == TokQuotedIdent || tok.Kind == TokLParen
}

func riskRank(r RiskLevel) int {
	switch r {
	case RiskHigh:
		return 3
	case RiskMedium:
		return 2
	default:
		return 1
	}
}
