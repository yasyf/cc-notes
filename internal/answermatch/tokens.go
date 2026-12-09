package answermatch

import "regexp"

var tokenRe = regexp.MustCompile(`[a-zA-Z_][a-zA-Z0-9_]*`)

// SplitIdentifier splits an identifier into its lowered form plus camelCase or snake_case sub-tokens.
func SplitIdentifier(token string) []string {
	lower := toLowerASCII(token)
	var parts []string
	if containsByte(token, '_') {
		split := splitByte(lower, '_')
		parts = make([]string, 0, len(split))
		for _, p := range split {
			if p != "" {
				parts = append(parts, p)
			}
		}
	} else {
		matches := camelFindAll(token)
		parts = make([]string, 0, len(matches))
		for _, m := range matches {
			parts = append(parts, toLowerASCII(m))
		}
	}
	if len(parts) >= 2 {
		return append([]string{lower}, parts...)
	}
	return []string{lower}
}

// Tokenize splits text into lowercase identifier tokens for BM25 ranking.
func Tokenize(text string) []string {
	raw := tokenRe.FindAllString(text, -1)
	if len(raw) == 0 {
		return nil
	}
	result := make([]string, 0, len(raw))
	for _, tok := range raw {
		result = append(result, SplitIdentifier(tok)...)
	}
	return result
}

// AnswerTokens returns the BM25 tokens for an answer's question, labels, and body.
func AnswerTokens(title string, tags []string, body string) []string {
	tokens := Tokenize(title)
	for _, tag := range tags {
		tokens = append(tokens, Tokenize(tag)...)
	}
	return append(tokens, Tokenize(body)...)
}

func camelFindAll(s string) []string {
	var out []string
	n := len(s)
	i := 0
	for i < n {
		c := s[i]
		switch {
		case isUpperASCII(c):
			j := i
			for j < n && isUpperASCII(s[j]) {
				j++
			}
			if j-i >= 2 && j < n && isLowerASCII(s[j]) {
				out = append(out, s[i:j-1])
				i = j - 1
				continue
			}
			if i+1 < n && isLowerASCII(s[i+1]) {
				k := i + 1
				for k < n && isLowerASCII(s[k]) {
					k++
				}
				out = append(out, s[i:k])
				i = k
				continue
			}
			out = append(out, s[i:j])
			i = j
		case isLowerASCII(c):
			k := i
			for k < n && isLowerASCII(s[k]) {
				k++
			}
			out = append(out, s[i:k])
			i = k
		case isDigitASCII(c):
			k := i
			for k < n && isDigitASCII(s[k]) {
				k++
			}
			out = append(out, s[i:k])
			i = k
		default:
			i++
		}
	}
	return out
}

func isUpperASCII(b byte) bool { return b >= 'A' && b <= 'Z' }
func isLowerASCII(b byte) bool { return b >= 'a' && b <= 'z' }
func isDigitASCII(b byte) bool { return b >= '0' && b <= '9' }

func toLowerASCII(s string) string {
	var changed bool
	for i := 0; i < len(s); i++ {
		if isUpperASCII(s[i]) {
			changed = true
			break
		}
	}
	if !changed {
		return s
	}
	b := []byte(s)
	for i := range b {
		if isUpperASCII(b[i]) {
			b[i] += 'a' - 'A'
		}
	}
	return string(b)
}

func containsByte(s string, c byte) bool {
	for i := 0; i < len(s); i++ {
		if s[i] == c {
			return true
		}
	}
	return false
}

func splitByte(s string, c byte) []string {
	var out []string
	start := 0
	for i := 0; i < len(s); i++ {
		if s[i] == c {
			out = append(out, s[start:i])
			start = i + 1
		}
	}
	return append(out, s[start:])
}
