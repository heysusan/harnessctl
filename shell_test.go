package main

import (
	"errors"
	"reflect"
	"testing"
)

func TestSplitWords(t *testing.T) {
	cases := map[string][]string{
		`a "b c" 'd e' f\ g`: {"a", "b c", "d e", "f g"},
		`ls&&echo x>>f`:      {"ls", "&&", "echo", "x", ">>", "f"},
		`echo "a \" b" 'c\'`: {"echo", `a " b`, `c\`},
		`echo a # comment`:   {"echo", "a"},
		`echo a#b`:           {"echo", "a#b"},
		`x ''`:               {"x", ""},
	}
	for line, expected := range cases {
		words, err := splitWords(line)
		if err != nil || !reflect.DeepEqual(words, expected) {
			t.Errorf("%s: %q (%v), expected %q", line, words, err, expected)
		}
	}
	if _, err := splitWords(`echo 'open`); !errors.Is(err, ErrUnclosedQuote) {
		t.Errorf("unclosed quote: ErrUnclosedQuote expected, got %v", err)
	}
}
