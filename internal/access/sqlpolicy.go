package access

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode"
)

type sqlAnalysis struct {
	Effect     string
	Normalized string
	Tokens     []string
}

var (
	sqlReadKeywords = map[string]bool{
		"select": true, "show": true, "describe": true, "desc": true,
		"explain": true, "values": true, "table": true, "help": true, "use": true,
	}
	sqlWriteKeywords = map[string]bool{
		"insert": true, "update": true, "create": true, "merge": true,
		"set": true, "reset": true, "lock": true, "unlock": true,
		"begin": true, "start": true, "commit": true, "rollback": true,
		"savepoint": true, "release": true, "vacuum": true, "analyze": true,
		"analyse": true, "cluster": true, "reindex": true, "refresh": true,
		"prepare": true, "execute": true, "deallocate": true, "listen": true,
		"notify": true, "unlisten": true, "discard": true, "checkpoint": true,
		"comment": true, "flush": true, "optimize": true, "repair": true,
	}
	sqlDestructiveKeywords = map[string]bool{
		"drop": true, "truncate": true, "delete": true, "alter": true,
		"grant": true, "revoke": true, "rename": true, "call": true,
		"do": true, "copy": true, "load": true, "replace": true,
		"shutdown": true, "kill": true, "install": true, "uninstall": true,
	}
	sqlDestructiveFunctions = map[string]bool{
		"pg_read_file": true, "pg_read_binary_file": true, "pg_ls_dir": true,
		"pg_stat_file": true, "pg_ls_logdir": true, "pg_ls_waldir": true,
		"pg_ls_archive_statusdir": true, "pg_ls_tmpdir": true,
		"lo_import": true, "lo_export": true, "lo_from_bytea": true,
		"lo_put": true, "lo_create": true, "lo_unlink": true,
		"dblink": true, "dblink_exec": true, "dblink_connect": true,
		"dblink_connect_u": true, "dblink_disconnect": true,
		"dblink_send_query": true, "dblink_get_result": true,
		"pg_terminate_backend": true, "pg_cancel_backend": true,
		"pg_reload_conf": true, "pg_rotate_logfile": true,
		"pg_switch_wal": true, "pg_switch_xlog": true,
		"pg_create_restore_point": true, "pg_promote": true,
		"pg_logical_emit_message": true, "pg_start_backup": true,
		"pg_stop_backup": true, "pg_backup_start": true, "pg_backup_stop": true,
		"pg_wal_replay_pause": true, "pg_wal_replay_resume": true,
		"pg_sleep": true, "pg_sleep_for": true, "pg_sleep_until": true,
		"load_file": true, "sys_exec": true, "sys_eval": true,
		"sleep": true, "benchmark": true,
	}
	sqlWriteFunctions = map[string]bool{
		"set_config": true, "nextval": true, "setval": true,
		"get_lock": true, "release_lock": true, "pg_notify": true,
		"pg_advisory_lock": true, "pg_advisory_xact_lock": true,
		"pg_try_advisory_lock": true, "pg_advisory_unlock": true,
		"setseed": true,
	}
)

// analyzeSQL tokenizes and classifies a single SQL statement. It fails closed:
// multiple statements, executable comments, unterminated literals, and unknown
// statement kinds are rejected before the query can reach the target database.
func analyzeSQL(engine, query string) (sqlAnalysis, error) {
	engine = normalizeDBEngine(engine)
	if engine == "" {
		return sqlAnalysis{}, errors.New("不支持的数据库引擎")
	}
	tokens, err := tokenizeSQL(engine, query)
	if err != nil {
		return sqlAnalysis{}, err
	}
	if len(tokens) > 0 && tokens[len(tokens)-1] == ";" {
		tokens = tokens[:len(tokens)-1]
	}
	if len(tokens) == 0 {
		return sqlAnalysis{}, errors.New("SQL 不能为空")
	}
	for _, tok := range tokens {
		if tok == ";" {
			return sqlAnalysis{}, errors.New("不允许多条 SQL 语句")
		}
	}
	first := tokens[0]
	if !isSQLWord(first) {
		return sqlAnalysis{}, fmt.Errorf("SQL 语句无法识别: %s", first)
	}
	effect, err := classifySQL(first, tokens)
	if err != nil {
		return sqlAnalysis{}, err
	}
	return sqlAnalysis{
		Effect:     effect,
		Normalized: strings.Join(tokens, " "),
		Tokens:     tokens,
	}, nil
}

func classifySQL(first string, tokens []string) (string, error) {
	hasDestructive := false
	hasWrite := false
	for i, tok := range tokens {
		if sqlDestructiveKeywords[tok] {
			hasDestructive = true
		}
		if sqlWriteKeywords[tok] {
			hasWrite = true
		}
		if tok == "into" && sqlReadKeywords[first] {
			hasWrite = true
		}
		if tok == "for" && i+1 < len(tokens) && (tokens[i+1] == "update" || tokens[i+1] == "share") {
			hasWrite = true
		}
		if tok == "into" && i+1 < len(tokens) && (tokens[i+1] == "outfile" || tokens[i+1] == "dumpfile") {
			hasDestructive = true
		}
		if i+1 < len(tokens) && tokens[i+1] == "(" {
			fn := strings.Trim(tok, "\"`")
			if sqlDestructiveFunctions[fn] {
				hasDestructive = true
			}
			if sqlWriteFunctions[fn] {
				hasWrite = true
			}
		}
	}
	if hasDestructive {
		return EffectDestructive, nil
	}
	if hasWrite {
		return EffectWrite, nil
	}
	if sqlReadKeywords[first] {
		return EffectRead, nil
	}
	if first == "with" {
		for _, tok := range tokens {
			if tok == "select" {
				return EffectRead, nil
			}
		}
	}
	return "", fmt.Errorf("无法识别 SQL 语句类型: %s", first)
}

func tokenizeSQL(engine, query string) ([]string, error) {
	if strings.ContainsRune(query, 0) {
		return nil, errors.New("SQL 包含 NUL")
	}
	var tokens []string
	i := 0
	n := len(query)
	for i < n {
		c := query[i]
		if c == ' ' || c == '\t' || c == '\r' || c == '\n' || c == '\f' || c == '\v' {
			i++
			continue
		}
		if c == '-' && i+1 < n && query[i+1] == '-' {
			if engine == EngineMySQL && i+2 < n && !isSQLSpace(query[i+2]) {
				// MySQL only treats "--" as a comment when followed by whitespace.
				tokens = append(tokens, "-", "-")
				i += 2
				continue
			}
			i += 2
			for i < n && query[i] != '\n' {
				i++
			}
			continue
		}
		if c == '#' && engine == EngineMySQL {
			for i < n && query[i] != '\n' {
				i++
			}
			continue
		}
		if c == '/' && i+1 < n && query[i+1] == '*' {
			if i+2 < n && query[i+2] == '!' {
				return nil, errors.New("不支持可执行注释 /*! ... */")
			}
			start := i
			i += 2
			depth := 1
			for i < n && depth > 0 {
				if i+1 < n && query[i] == '/' && query[i+1] == '*' && engine == EnginePostgres {
					depth++
					i += 2
					continue
				}
				if i+1 < n && query[i] == '*' && query[i+1] == '/' {
					depth--
					i += 2
					continue
				}
				i++
			}
			if depth != 0 {
				return nil, errors.New("SQL 块注释未闭合")
			}
			_ = start
			continue
		}
		if c == '\'' {
			next, _, err := scanQuotedSQL(query, i, '\'')
			if err != nil {
				return nil, err
			}
			tokens = append(tokens, "?")
			i = next
			continue
		}
		if c == '"' {
			next, content, err := scanQuotedSQL(query, i, '"')
			if err != nil {
				return nil, err
			}
			if strings.TrimSpace(content) == "" {
				tokens = append(tokens, "?")
			} else {
				tokens = append(tokens, `"`+strings.ToLower(content)+`"`)
			}
			i = next
			continue
		}
		if c == '`' && engine == EngineMySQL {
			next, content, err := scanQuotedSQL(query, i, '`')
			if err != nil {
				return nil, err
			}
			tokens = append(tokens, "`"+strings.ToLower(content)+"`")
			i = next
			continue
		}
		if c == '$' && engine == EnginePostgres {
			if next, ok, err := skipDollarQuotedSQL(query, i); err != nil {
				return nil, err
			} else if ok {
				tokens = append(tokens, "?")
				i = next
				continue
			}
		}
		if isSQLWordStart(c) {
			start := i
			i++
			for i < n && isSQLWordPart(query[i]) {
				i++
			}
			tokens = append(tokens, strings.ToLower(query[start:i]))
			continue
		}
		if (c >= '0' && c <= '9') || (c == '.' && i+1 < n && query[i+1] >= '0' && query[i+1] <= '9') {
			i++
			for i < n {
				ch := query[i]
				if (ch >= '0' && ch <= '9') || ch == '.' || ch == 'e' || ch == 'E' ||
					((ch == '+' || ch == '-') && i > 0 && (query[i-1] == 'e' || query[i-1] == 'E')) {
					i++
					continue
				}
				break
			}
			tokens = append(tokens, "?")
			continue
		}
		if i+1 < n {
			two := query[i : i+2]
			switch two {
			case "::", "!=", "<>", "<=", ">=", "||", "&&", "->", ":=":
				tokens = append(tokens, two)
				i += 2
				continue
			}
		}
		if c == ';' {
			tokens = append(tokens, ";")
		} else {
			tokens = append(tokens, string(c))
		}
		i++
	}
	return tokens, nil
}

func scanQuotedSQL(s string, start int, quote byte) (int, string, error) {
	var b strings.Builder
	i := start + 1
	for i < len(s) {
		c := s[i]
		if c == '\\' {
			return 0, "", errors.New("SQL 字符串包含反斜杠转义，暂不支持")
		}
		if c == quote {
			if i+1 < len(s) && s[i+1] == quote {
				b.WriteByte(quote)
				i += 2
				continue
			}
			return i + 1, b.String(), nil
		}
		b.WriteByte(c)
		i++
	}
	return 0, "", errors.New("SQL 引号未闭合")
}

func skipDollarQuotedSQL(s string, start int) (int, bool, error) {
	i := start + 1
	for i < len(s) && isDollarTagChar(s[i]) {
		i++
	}
	if i >= len(s) || s[i] != '$' {
		return start, false, nil
	}
	tag := s[start : i+1]
	end := strings.Index(s[i+1:], tag)
	if end < 0 {
		return 0, true, errors.New("SQL dollar-quote 未闭合")
	}
	return i + 1 + end + len(tag), true, nil
}

func isDollarTagChar(c byte) bool {
	return c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
}

func isSQLSpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\r' || c == '\n' || c == '\f' || c == '\v'
}

func isSQLWordStart(c byte) bool {
	return c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= 0x80
}

func isSQLWordPart(c byte) bool {
	return isSQLWordStart(c) || c >= '0' && c <= '9' || c == '$'
}

func isSQLWord(tok string) bool {
	if tok == "" {
		return false
	}
	for i, r := range tok {
		if i == 0 && r != '_' && !unicode.IsLetter(r) {
			return false
		}
		if i > 0 && r != '_' && r != '$' && !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			return false
		}
	}
	return true
}

func compileSQLPolicyPattern(pattern string) (*regexp.Regexp, error) {
	if strings.TrimSpace(pattern) == "" {
		return nil, errors.New("SQL 规则不能为空")
	}
	return regexp.Compile("(?i:" + pattern + ")")
}

func matchSQLPatterns(patterns []string, normalized string) bool {
	for _, pattern := range patterns {
		re, err := compileSQLPolicyPattern(pattern)
		if err == nil && re.MatchString(normalized) {
			return true
		}
	}
	return false
}
