package answermatch

import (
	"slices"
	"strings"
	"testing"
)

func TestSplitIdentifier(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		token string
		want  []string
	}{
		{"camelCase", "getHTTPResponse", []string{"gethttpresponse", "get", "http", "response"}},
		{"PascalCase", "HandlerStack", []string{"handlerstack", "handler", "stack"}},
		{"acronym prefix", "XMLParser", []string{"xmlparser", "xml", "parser"}},
		{"acronym mid", "ABCdef", []string{"abcdef", "ab", "cdef"}},
		{"snake", "my_func", []string{"my_func", "my", "func"}},
		{"snake multi", "a_b_c", []string{"a_b_c", "a", "b", "c"}},
		{"single part no subparts", "simple", []string{"simple"}},
		{"all-caps single", "HTTP", []string{"http"}},
		{"digits", "foo2Bar", []string{"foo2bar", "foo", "2", "bar"}},
		{"leading underscore", "_private", []string{"_private"}},
		{"dunder collapses", "__init__", []string{"__init__"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := SplitIdentifier(tt.token); !slices.Equal(got, tt.want) {
				t.Errorf("SplitIdentifier(%q) = %v, want %v", tt.token, got, tt.want)
			}
		})
	}
}

func TestTokenize(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		text string
		want []string
	}{
		{"call expr", "getHTTPResponse(x)", []string{"gethttpresponse", "get", "http", "response", "x"}},
		{"mixed", "my_func and simpleName", []string{"my_func", "my", "func", "and", "simplename", "simple", "name"}},
		{"sql", "CREATE TABLE users", []string{"create", "table", "users"}},
		{"empty", "", nil},
		{"punctuation only", "-->", nil},
		{"digits only", "403 500", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Tokenize(tt.text); !slices.Equal(got, tt.want) {
				t.Errorf("Tokenize(%q) = %v, want %v", tt.text, got, tt.want)
			}
		})
	}
}

func TestAnswerTokens(t *testing.T) {
	t.Parallel()
	got := AnswerTokens("Cache backend?", []string{"scope:durable", "match:proxy edge"}, "Use my_cache")
	want := []string{"cache", "backend", "scope", "durable", "match", "proxy", "edge", "use", "my_cache", "my", "cache"}
	if !slices.Equal(got, want) {
		t.Fatalf("AnswerTokens = %v, want %v", got, want)
	}
}

func BenchmarkTokenize(b *testing.B) {
	text := strings.Repeat("proxy edge403s cache_writes HandlerStack calls /data/v1\n", 200)
	b.ReportAllocs()
	for range b.N {
		if len(Tokenize(text)) == 0 {
			b.Fatal("empty token slice")
		}
	}
}
