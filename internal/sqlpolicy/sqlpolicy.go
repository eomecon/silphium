// Package sqlpolicy classifies a single database statement into read, write or
// destructive before it reaches the target database. It is shared by the
// access broker (policy and approval decisions) and covers the engines mink
// can execute: the SQL dialects (mysql, postgres, clickhouse, mssql, sqlite,
// trino), surrealdb and redis.
//
// The classifier fails closed: a statement it cannot place is destructive (so
// it needs approval), while an empty statement, multiple statements, or a
// lexically broken one is rejected with an error.
package sqlpolicy

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode"
)

const (
	EffectRead        = "read"
	EffectWrite       = "write"
	EffectDestructive = "destructive"
)

type Analysis struct {
	Effect     string
	Normalized string
	Tokens     []string
}

var (
	ErrEmpty             = errors.New("空语句")
	ErrMultiStatement    = errors.New("包含多条语句")
	ErrUnsupportedEngine = errors.New("不支持的数据库引擎")
	ErrInvalid           = errors.New("无法解析语句")
)

// Analyze classifies one statement for the given canonical engine name.
// Callers normalize aliases (pg, mariadb, ...) before calling.
func Analyze(engine, sql string) (Analysis, error) {
	e := strings.ToLower(strings.TrimSpace(engine))
	switch e {
	case "mysql", "postgres", "clickhouse", "mssql", "sqlite", "trino":
		return analyzeSQL(e, sql)
	case "surrealdb":
		return analyzeSurreal(sql)
	case "redis":
		return analyzeRedis(sql)
	default:
		return Analysis{}, fmt.Errorf("%w: %s", ErrUnsupportedEngine, engine)
	}
}

// CompilePattern compiles a query_allow / query_deny regular expression. Every
// pattern is matched case-insensitively against the normalized statement.
func CompilePattern(pattern string) (*regexp.Regexp, error) {
	if strings.TrimSpace(pattern) == "" {
		return nil, errors.New("SQL 规则不能为空")
	}
	return regexp.Compile("(?i:" + pattern + ")")
}

// MatchPatterns reports whether the normalized statement matches any pattern.
func MatchPatterns(patterns []string, normalized string) bool {
	for _, pattern := range patterns {
		re, err := CompilePattern(pattern)
		if err == nil && re.MatchString(normalized) {
			return true
		}
	}
	return false
}

var (
	sqlReadKeywords = map[string]bool{
		"select": true, "show": true, "describe": true, "desc": true,
		"explain": true, "values": true, "table": true, "help": true, "use": true,
		"exists": true, "prql": true,
	}
	sqlWriteKeywords = map[string]bool{
		"insert": true, "update": true, "upsert": true, "create": true, "alter": true,
		"rename": true, "merge": true, "set": true, "reset": true, "lock": true, "unlock": true,
		"begin": true, "start": true, "commit": true, "rollback": true,
		"savepoint": true, "release": true, "vacuum": true, "analyze": true,
		"analyse": true, "cluster": true, "reindex": true, "refresh": true,
		"prepare": true, "execute": true, "exec": true, "deallocate": true,
		"listen": true, "notify": true, "unlisten": true, "discard": true,
		"checkpoint": true, "comment": true, "flush": true, "optimize": true,
		"repair": true, "declare": true,
	}
	// sqlDestructiveKeywords are checked at any position (inside CTEs and
	// subqueries) because they remove or rewrite data.
	sqlDestructiveKeywords = map[string]bool{
		"drop": true, "truncate": true, "delete": true,
	}
	// sqlDestructiveFirstKeywords are destructive only as the leading
	// statement keyword, so an identifier or column with the same name does
	// not turn an ordinary read into a destructive statement.
	sqlDestructiveFirstKeywords = map[string]bool{
		"grant": true, "revoke": true, "call": true, "do": true, "copy": true,
		"load": true, "replace": true, "shutdown": true, "kill": true,
		"install": true, "uninstall": true, "backup": true, "restore": true,
		"dbcc": true, "pragma": true, "attach": true, "detach": true, "system": true,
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
		"load_file": true, "load_extension": true, "sys_exec": true, "sys_eval": true,
		"sleep": true, "benchmark": true,
		// ClickHouse table functions reach outside the database or block.
		"file": true, "url": true, "s3": true, "hdfs": true, "remote": true,
		"remotesecure": true, "jdbc": true, "odbc": true, "mysql": true,
		"postgresql": true, "mongodb": true, "redis": true,
		"azureblobstorage": true, "gcs": true, "iceberg": true, "deltalake": true,
		// SQL Server escape hatches.
		"xp_cmdshell": true, "openrowset": true, "opendatasource": true,
		"openquery": true, "sp_oacreate": true, "sp_oamethod": true,
		"sp_executesql": true,
	}
	sqlWriteFunctions = map[string]bool{
		"set_config": true, "nextval": true, "setval": true,
		"get_lock": true, "release_lock": true, "pg_notify": true,
		"pg_advisory_lock": true, "pg_advisory_xact_lock": true,
		"pg_try_advisory_lock": true, "pg_advisory_unlock": true,
		"setseed": true,
	}
)

type sqlDialect struct {
	backtick      bool // `ident` quoted identifier
	brackets      bool // [ident] quoted identifier
	hashComment   bool // # line comment
	nestedComment bool // nested /* */ block comments
	dollarQuote   bool // $tag$ ... $tag$ string literals
	mysqlDash     bool // "--" starts a comment only when followed by whitespace
}

func dialectFor(engine string) sqlDialect {
	switch engine {
	case "mysql":
		return sqlDialect{backtick: true, hashComment: true, mysqlDash: true}
	case "clickhouse":
		return sqlDialect{backtick: true}
	case "sqlite":
		return sqlDialect{backtick: true, brackets: true}
	case "mssql":
		return sqlDialect{brackets: true}
	case "postgres":
		return sqlDialect{nestedComment: true, dollarQuote: true}
	default: // trino
		return sqlDialect{}
	}
}

func analyzeSQL(engine, query string) (Analysis, error) {
	tokens, err := tokenizeSQL(engine, query)
	if err != nil {
		return Analysis{}, err
	}
	if len(tokens) > 0 && tokens[len(tokens)-1] == ";" {
		tokens = tokens[:len(tokens)-1]
	}
	if len(tokens) == 0 {
		return Analysis{}, ErrEmpty
	}
	for _, tok := range tokens {
		if tok == ";" {
			return Analysis{}, ErrMultiStatement
		}
	}
	first := tokens[0]
	if !isSQLWord(first) {
		return Analysis{}, fmt.Errorf("%w: %s", ErrInvalid, first)
	}
	return Analysis{
		Effect:     classifySQL(first, tokens),
		Normalized: strings.Join(tokens, " "),
		Tokens:     tokens,
	}, nil
}

// classifySQL always returns an effect: a statement it cannot place is
// destructive so it can only run after a human approves it.
func classifySQL(first string, tokens []string) string {
	hasDestructive := sqlDestructiveFirstKeywords[first]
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
			fn := strings.Trim(tok, "\"`[]")
			if sqlDestructiveFunctions[fn] {
				hasDestructive = true
			}
			if sqlWriteFunctions[fn] {
				hasWrite = true
			}
		}
	}
	if hasDestructive {
		return EffectDestructive
	}
	if hasWrite {
		return EffectWrite
	}
	if sqlReadKeywords[first] {
		return EffectRead
	}
	if first == "with" {
		for _, tok := range tokens {
			if tok == "select" {
				return EffectRead
			}
		}
	}
	return EffectDestructive
}

func tokenizeSQL(engine, query string) ([]string, error) {
	if strings.ContainsRune(query, 0) {
		return nil, fmt.Errorf("%w: SQL 包含 NUL", ErrInvalid)
	}
	d := dialectFor(engine)
	var tokens []string
	i := 0
	n := len(query)
	for i < n {
		c := query[i]
		if isSQLSpace(c) {
			i++
			continue
		}
		if c == '-' && i+1 < n && query[i+1] == '-' {
			if d.mysqlDash && i+2 < n && !isSQLSpace(query[i+2]) {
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
		if c == '#' && d.hashComment {
			for i < n && query[i] != '\n' {
				i++
			}
			continue
		}
		if c == '/' && i+1 < n && query[i+1] == '*' {
			if i+2 < n && query[i+2] == '!' {
				return nil, fmt.Errorf("%w: 不支持可执行注释 /*! ... */", ErrInvalid)
			}
			i += 2
			depth := 1
			for i < n && depth > 0 {
				if i+1 < n && query[i] == '/' && query[i+1] == '*' && d.nestedComment {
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
				return nil, fmt.Errorf("%w: SQL 块注释未闭合", ErrInvalid)
			}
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
		if c == '`' && d.backtick {
			next, content, err := scanQuotedSQL(query, i, '`')
			if err != nil {
				return nil, err
			}
			tokens = append(tokens, "`"+strings.ToLower(content)+"`")
			i = next
			continue
		}
		if c == '[' && d.brackets {
			next, content, err := scanBracketSQL(query, i)
			if err != nil {
				return nil, err
			}
			tokens = append(tokens, "["+strings.ToLower(content)+"]")
			i = next
			continue
		}
		if c == '$' && d.dollarQuote {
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
			case "::", "!=", "<>", "<=", ">=", "||", "&&", "->", ":=", "!~", "~*", "@>", "<@":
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
			return 0, "", fmt.Errorf("%w: SQL 字符串包含反斜杠转义，暂不支持", ErrInvalid)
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
	return 0, "", fmt.Errorf("%w: SQL 引号未闭合", ErrInvalid)
}

func scanBracketSQL(s string, start int) (int, string, error) {
	var b strings.Builder
	i := start + 1
	for i < len(s) {
		c := s[i]
		if c == ']' {
			if i+1 < len(s) && s[i+1] == ']' {
				b.WriteByte(']')
				i += 2
				continue
			}
			return i + 1, b.String(), nil
		}
		b.WriteByte(c)
		i++
	}
	return 0, "", fmt.Errorf("%w: SQL 方括号标识符未闭合", ErrInvalid)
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
		return 0, true, fmt.Errorf("%w: SQL dollar-quote 未闭合", ErrInvalid)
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

// ---- surrealdb ----

var (
	surrealReadKeywords = map[string]bool{
		"select": true, "info": true, "return": true, "live": true, "show": true,
	}
	surrealWriteKeywords = map[string]bool{
		"insert": true, "update": true, "upsert": true, "create": true,
		"relate": true, "let": true, "use": true, "begin": true, "commit": true,
		"cancel": true, "define": true,
	}
	surrealDestructiveKeywords = map[string]bool{
		"delete": true, "remove": true, "kill": true, "rebuild": true,
	}
)

func analyzeSurreal(query string) (Analysis, error) {
	tokens, err := tokenizeSurreal(query)
	if err != nil {
		return Analysis{}, err
	}
	if len(tokens) > 0 && tokens[len(tokens)-1] == ";" {
		tokens = tokens[:len(tokens)-1]
	}
	if len(tokens) == 0 {
		return Analysis{}, ErrEmpty
	}
	for _, tok := range tokens {
		if tok == ";" {
			return Analysis{}, ErrMultiStatement
		}
	}
	first := tokens[0]
	if !isSQLWord(first) {
		return Analysis{}, fmt.Errorf("%w: %s", ErrInvalid, first)
	}
	effect := EffectDestructive
	if surrealReadKeywords[first] {
		effect = EffectRead
	}
	for _, tok := range tokens[1:] {
		if surrealDestructiveKeywords[tok] {
			effect = EffectDestructive
			break
		}
		if surrealWriteKeywords[tok] {
			effect = EffectWrite
		}
	}
	if _, isWrite := surrealWriteKeywords[first]; isWrite {
		effect = EffectWrite
	}
	if _, isDestructive := surrealDestructiveKeywords[first]; isDestructive {
		effect = EffectDestructive
	}
	return Analysis{
		Effect:     effect,
		Normalized: strings.Join(tokens, " "),
		Tokens:     tokens,
	}, nil
}

func tokenizeSurreal(query string) ([]string, error) {
	if strings.ContainsRune(query, 0) {
		return nil, fmt.Errorf("%w: 语句包含 NUL", ErrInvalid)
	}
	var tokens []string
	i := 0
	n := len(query)
	for i < n {
		c := query[i]
		if isSQLSpace(c) {
			i++
			continue
		}
		if (c == '-' && i+1 < n && query[i+1] == '-') || (c == '/' && i+1 < n && query[i+1] == '/') || c == '#' {
			for i < n && query[i] != '\n' {
				i++
			}
			continue
		}
		if c == '/' && i+1 < n && query[i+1] == '*' {
			end := strings.Index(query[i+2:], "*/")
			if end < 0 {
				return nil, fmt.Errorf("%w: 块注释未闭合", ErrInvalid)
			}
			i = i + 2 + end + 2
			continue
		}
		if c == '\'' || c == '"' {
			next, err := scanSurrealString(query, i, c)
			if err != nil {
				return nil, err
			}
			tokens = append(tokens, "?")
			i = next
			continue
		}
		if c == '`' {
			next, content, err := scanSurrealQuoted(query, i, '`', '`')
			if err != nil {
				return nil, err
			}
			tokens = append(tokens, "`"+strings.ToLower(content)+"`")
			i = next
			continue
		}
		if c == 0xe2 && i+2 < n && query[i+1] == 0x9f && query[i+2] == 0xa8 {
			// ⟨ ... ⟩ identifier quotes (U+27E8 / U+27E9)
			next, content, err := scanSurrealQuoted(query, i, 0, 0)
			if err != nil {
				return nil, err
			}
			tokens = append(tokens, "`"+strings.ToLower(content)+"`")
			i = next
			continue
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
			case "::", "!=", "<>", "<=", ">=", "||", "&&", "->", ":=", "..", "=~", "!~", "?=", "?~", "??", "?:", "+=", "-=", "@@":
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

// scanSurrealString scans a quoted string literal; backslash escapes are
// consumed so the closing quote is found reliably.
func scanSurrealString(s string, start int, quote byte) (int, error) {
	i := start + 1
	for i < len(s) {
		c := s[i]
		if c == '\\' {
			i += 2
			continue
		}
		if c == quote {
			if i+1 < len(s) && s[i+1] == quote {
				i += 2
				continue
			}
			return i + 1, nil
		}
		i++
	}
	return 0, fmt.Errorf("%w: 字符串引号未闭合", ErrInvalid)
}

// scanSurrealQuoted scans an identifier quoted with backticks or the angle
// brackets ⟨ ⟩ (3-byte UTF-8 each).
func scanSurrealQuoted(s string, start int, open, close byte) (int, string, error) {
	if open == 0 {
		// ⟨ ... ⟩
		i := start + 3
		for i < len(s) {
			if s[i] == 0xe2 && i+2 < len(s) && s[i+1] == 0x9f && s[i+2] == 0xa9 {
				return i + 3, s[start+3 : i], nil
			}
			i++
		}
		return 0, "", fmt.Errorf("%w: 标识符引号未闭合", ErrInvalid)
	}
	var b strings.Builder
	i := start + 1
	for i < len(s) {
		c := s[i]
		if c == '\\' && i+1 < len(s) {
			b.WriteByte(s[i+1])
			i += 2
			continue
		}
		if c == close {
			if i+1 < len(s) && s[i+1] == close && open == close {
				b.WriteByte(close)
				i += 2
				continue
			}
			return i + 1, b.String(), nil
		}
		b.WriteByte(c)
		i++
	}
	return 0, "", fmt.Errorf("%w: 标识符引号未闭合", ErrInvalid)
}

// ---- redis ----

var (
	redisReadCommands = map[string]bool{
		"get": true, "mget": true, "strlen": true, "exists": true, "type": true,
		"ttl": true, "pttl": true, "keys": true, "scan": true, "hget": true,
		"hmget": true, "hgetall": true, "hkeys": true, "hvals": true, "hlen": true,
		"hexists": true, "hstrlen": true, "hrandfield": true, "lrange": true,
		"llen": true, "lindex": true, "lpos": true, "smembers": true, "scard": true,
		"sismember": true, "smismember": true, "srandmember": true, "sscan": true,
		"hscan": true, "zscan": true, "zrange": true, "zrevrange": true,
		"zrangebyscore": true, "zrevrangebyscore": true, "zrangebylex": true,
		"zrevrangebylex": true, "zcard": true, "zscore": true, "zcount": true,
		"zlexcount": true, "zrank": true, "zrevrank": true, "zrandmember": true,
		"dbsize": true, "info": true, "ping": true, "echo": true, "time": true,
		"randomkey": true, "dump": true, "xrange": true, "xrevrange": true,
		"xlen": true, "xinfo": true, "xpending": true, "xread": true,
		"object": true, "memory": true, "bitcount": true, "bitpos": true,
		"getrange": true, "getbit": true, "substr": true, "sinter": true,
		"sunion": true, "sdiff": true, "sintercard": true, "geodist": true,
		"geopos": true, "geohash": true, "geosearch": true, "pfcount": true,
		"lastsave": true, "role": true, "command": true, "lolwut": true,
		"expiretime": true, "pexpiretime": true, "touch": true,
	}
	redisWriteCommands = map[string]bool{
		"set": true, "setnx": true, "setex": true, "psetex": true, "mset": true,
		"msetnx": true, "setrange": true, "setbit": true, "append": true,
		"incr": true, "incrby": true, "incrbyfloat": true, "decr": true,
		"decrby": true, "hset": true, "hmset": true, "hsetnx": true,
		"hincrby": true, "hincrbyfloat": true, "lpush": true, "rpush": true,
		"lpushx": true, "rpushx": true, "lset": true, "lrem": true, "linsert": true,
		"sadd": true, "smove": true, "zadd": true, "zincrby": true,
		"zrangestore": true, "sinterstore": true, "sunionstore": true,
		"sdiffstore": true, "expire": true, "pexpire": true, "expireat": true,
		"pexpireat": true, "persist": true, "publish": true, "subscribe": true,
		"psubscribe": true, "unsubscribe": true, "punsubscribe": true,
		"multi": true, "exec": true, "discard": true, "watch": true,
		"unwatch": true, "geoadd": true, "xadd": true, "xtrim": true,
		"xgroup": true, "xack": true, "xclaim": true, "xautoclaim": true,
		"xreadgroup": true, "xsetid": true, "pfadd": true, "pfmerge": true,
		"copy": true, "wait": true, "readonly": true, "readwrite": true,
		"getex": true, "setexat": true,
	}
	redisDestructiveCommands = map[string]bool{
		"del": true, "unlink": true, "flushall": true, "flushdb": true,
		"config": true, "shutdown": true, "script": true, "function": true,
		"eval": true, "eval_ro": true, "evalsha": true, "evalsha_ro": true,
		"fcall": true, "fcall_ro": true, "swapdb": true, "migrate": true,
		"restore": true, "debug": true, "acl": true, "client": true,
		"monitor": true, "save": true, "bgsave": true, "bgrewriteaof": true,
		"slaveof": true, "replicaof": true, "failover": true, "cluster": true,
		"sync": true, "psync": true, "module": true, "hdel": true, "lpop": true,
		"rpop": true, "blpop": true, "brpop": true, "lmpop": true, "blmpop": true,
		"spop": true, "srem": true, "zrem": true, "zremrangebyrank": true,
		"zremrangebyscore": true, "zremrangebylex": true,
		"ltrim": true, "getdel": true, "rename": true, "renamenx": true,
		"move": true, "sort": true, "bitop": true, "xdel": true,
		"latency": true, "slowlog": true, "reset": true, "hello": true,
		"auth": true, "select": true, "quit": true,
	}
)

func analyzeRedis(query string) (Analysis, error) {
	fields, err := splitRedisCommand(query)
	if err != nil {
		return Analysis{}, err
	}
	if len(fields) == 0 {
		return Analysis{}, ErrEmpty
	}
	cmd := strings.ToLower(fields[0])
	var effect string
	switch {
	case cmd == "config":
		if len(fields) > 1 && strings.EqualFold(fields[1], "get") {
			effect = EffectRead
		} else {
			effect = EffectDestructive
		}
	case redisDestructiveCommands[cmd]:
		effect = EffectDestructive
	case redisReadCommands[cmd]:
		effect = EffectRead
	case redisWriteCommands[cmd]:
		effect = EffectWrite
	default:
		effect = EffectDestructive
	}
	lower := make([]string, len(fields))
	for i, f := range fields {
		lower[i] = strings.ToLower(f)
	}
	return Analysis{
		Effect:     effect,
		Normalized: strings.Join(lower, " "),
		Tokens:     lower,
	}, nil
}

// splitRedisCommand splits one Redis command line into fields. Newlines and
// semicolons are rejected: a single call carries exactly one command.
func splitRedisCommand(query string) ([]string, error) {
	if strings.ContainsRune(query, 0) {
		return nil, fmt.Errorf("%w: 命令包含 NUL", ErrInvalid)
	}
	if strings.ContainsAny(query, "\r\n;") {
		return nil, ErrMultiStatement
	}
	var fields []string
	i := 0
	n := len(query)
	for i < n {
		for i < n && isSQLSpace(query[i]) {
			i++
		}
		if i >= n {
			break
		}
		c := query[i]
		if c == '\'' || c == '"' {
			quote := c
			i++
			var b strings.Builder
			closed := false
			for i < n {
				ch := query[i]
				if ch == '\\' && i+1 < n {
					b.WriteByte(query[i+1])
					i += 2
					continue
				}
				if ch == quote {
					closed = true
					i++
					break
				}
				b.WriteByte(ch)
				i++
			}
			if !closed {
				return nil, fmt.Errorf("%w: 引号未闭合", ErrInvalid)
			}
			if i < n && !isSQLSpace(query[i]) {
				return nil, fmt.Errorf("%w: 引号后缺少分隔", ErrInvalid)
			}
			fields = append(fields, b.String())
			continue
		}
		start := i
		for i < n && !isSQLSpace(query[i]) {
			i++
		}
		fields = append(fields, query[start:i])
	}
	return fields, nil
}
