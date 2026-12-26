package pgroles

import (
	"errors"
	"strings"
)

var errSyntax = errors.New("无法识别备份的 PostgreSQL 角色依赖语句")

// statement reads pg_restore output, not user SQL. Skip psql directives,
// comments, nested expressions, function bodies and data literals.
func statement(s string) ([]string, string, error) {
	var tokens []string
	depth := 0
	for len(s) != 0 {
		s = strings.TrimLeft(s, " \r\n\t")
		if s == "" {
			break
		}
		if strings.HasPrefix(s, "--") || s[0] == '\\' {
			_, s, _ = strings.Cut(s, "\n")
			continue
		}
		if strings.HasPrefix(s, "/*") {
			_, rest, ok := strings.Cut(s[2:], "*/")
			if !ok {
				return nil, "", errSyntax
			}
			s = rest
			continue
		}
		if s[0] == '$' {
			if end := strings.IndexByte(s[1:], '$'); end >= 0 && !strings.ContainsAny(s[1:1+end], " \r\n\t();") {
				tag := s[:end+2]
				_, rest, ok := strings.Cut(s[len(tag):], tag)
				if !ok {
					return nil, "", errSyntax
				}
				s = rest
				continue
			}
		}
		escape := strings.HasPrefix(s, "E'") || strings.HasPrefix(s, "e'")
		if escape {
			s = s[1:]
		}
		n := 1
		switch s[0] {
		case ';':
			if depth == 0 {
				return tokens, s[1:], nil
			}
		case '(':
			depth++
		case ')':
			if depth == 0 {
				return nil, "", errSyntax
			}
			depth--
		case '\'', '"':
			for {
				if n >= len(s) {
					return nil, "", errSyntax
				}
				if escape && s[n] == '\\' {
					n += 2
					continue
				}
				if s[n] == s[0] {
					n++
					if n == len(s) || s[n] != s[0] {
						break
					}
				}
				n++
			}
		case ',':
		default:
			for n < len(s) && !strings.ContainsRune(" \r\n\t();,'\"", rune(s[n])) {
				n++
			}
		}
		if depth == 0 && s[0] != '\'' && s[0] != ')' {
			if len(tokens) > 65536 {
				return nil, "", errSyntax
			}
			tokens = append(tokens, s[:n])
		}
		s = s[n:]
	}
	if depth != 0 || len(tokens) != 0 {
		return nil, "", errSyntax
	}
	return tokens, "", nil
}
