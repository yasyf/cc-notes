package answermatch

import (
	"slices"
	"strings"
	"testing"
)

func TestTokenize(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		text string
		want []string
	}{
		{"prose", "S3 Express lost the no-slower test", []string{"s3", "express", "lost", "the", "no", "slower", "test"}},
		{"identifiers stay whole", "getHTTPResponse(my_func)", []string{"gethttpresponse", "my", "func"}},
		{"numbers", "8,250-line limit", []string{"8", "250", "line", "limit"}},
		{"empty", "", nil},
		{"punctuation only", "-->", nil},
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
	got := AnswerTokens("Cache backend?", []string{"scope:durable", "match:proxy edge"}, "Use my_cache", "Spend cap: raise by 2500")
	want := []string{"cache", "backend", "scope", "durable", "match", "proxy", "edge", "use", "my", "cache", "spend", "cap", "raise", "by", "2500"}
	if !slices.Equal(got, want) {
		t.Fatalf("AnswerTokens = %v, want %v", got, want)
	}
	empty := AnswerTokens("Cache backend?", []string{"scope:durable"}, "Use my_cache", "")
	wantEmpty := []string{"cache", "backend", "scope", "durable", "use", "my", "cache"}
	if !slices.Equal(empty, wantEmpty) {
		t.Fatalf("AnswerTokens without retrieval text = %v, want %v", empty, wantEmpty)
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
