package answermatch

import "testing"

func TestIsContentWord(t *testing.T) {
	t.Parallel()
	for word, want := range map[string]bool{
		"":       false,
		"a":      false,
		"to":     false,
		"the":    false,
		"and":    false,
		"old":    false,
		"nebula": true,
		"redis":  true,
		"quasar": true,
	} {
		if got := IsContentWord(word); got != want {
			t.Errorf("IsContentWord(%q) = %v, want %v", word, got, want)
		}
	}
}
