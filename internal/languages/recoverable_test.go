package languages

import (
	"bufio"
	"encoding/json"
	"os"
	"testing"
)

func TestDirectionReversed(t *testing.T) {
	got, ok := Direction{Source: "ja", Target: "en"}.Reversed()
	if !ok || got != (Direction{Source: "en", Target: "ja"}) {
		t.Fatalf("Reversed = %+v, %v", got, ok)
	}
	for _, d := range []Direction{{}, {Target: "ja"}, {Source: "ja"}} {
		if got, ok := d.Reversed(); ok || got != (Direction{}) {
			t.Errorf("%+v.Reversed() = %+v, %v; want none", d, got, ok)
		}
	}
}

// "Translate again" (Issue #205) promises that a wrong guess is one action away
// from the right direction. That needs every row to be translated at all
// (ok), and the expected direction to be the guess or its reverse. Whether the
// guess itself is right is the business of the other direction tests.
func TestDirectionRecoverableByRetranslate(t *testing.T) {
	wrong := 0
	check := func(name string, pair []string, input, source string) {
		t.Helper()
		target := pair[0]
		if target == source {
			target = pair[1]
		}
		want := Direction{Source: source, Target: target}
		got, ok := DirectionFor(pair, input)
		if !ok {
			t.Errorf("%s: %q is not translated, so it cannot be translated again", name, input)
			return
		}
		if got == want {
			return
		}
		wrong++
		if back, ok := got.Reversed(); !ok || back != want {
			t.Errorf("%s: %q: guess %+v, reversed %+v; want %+v", name, input, got, back, want)
		}
	}

	f, err := os.Open("testdata/direction_corpus.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	rows := 0
	for scanner := bufio.NewScanner(f); scanner.Scan(); {
		rows++
		var tc struct {
			Input    string
			Pair     []string
			Expected string `json:"expected_source"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &tc); err != nil {
			t.Fatalf("row %d: %v", rows, err)
		}
		check("corpus", tc.Pair, tc.Input, tc.Expected)
	}
	if rows != 101 {
		t.Fatalf("read %d corpus rows, want 101", rows)
	}

	// The rows of issue #205. Row 7 is stand-in text; rows 8 and 9 are
	// debatable, with the direction the issue's measurement assumed.
	jaEn, enRu, enZh := []string{"ja", "en"}, []string{"en", "ru"}, []string{"en", "zh-hans"}
	for _, tc := range []struct {
		name, input string
		pair        []string
		source      string
	}{
		{"issue row 1", "The concept of わびさび is central to Japanese aesthetics and design philosophy", jaEn, "en"},
		{"issue row 2", "people say お疲れ様 to each other every day after work", jaEn, "en"},
		{"issue row 3", "田中さん、please review this document by Friday", jaEn, "en"},
		{"issue row 4", "Please forward the attached file to 田中さん", jaEn, "en"},
		{"issue row 5", "I hope you are well, 田中さん.", jaEn, "en"},
		{"issue row 6", "I love 寿司", jaEn, "en"},
		{"issue row 7", "Hi all,\nplease find the report attached and send me your comments.\n\n株式会社サンプル\n営業部 山田太郎", jaEn, "en"},
		{"issue row 8", "以下を翻訳: The quick brown fox jumps over the lazy dog", jaEn, "en"},
		{"issue row 9", "Привет, this is a test of the new system", enRu, "en"},
		{"issue row 10", "npm run build и потом npm run test", enRu, "ru"},
		{"issue row 11", "npm run build 之后再 npm run test", enZh, "zh-hans"},
	} {
		check(tc.name, tc.pair, tc.input, tc.source)
	}
	t.Logf("%d rows are guessed wrongly and recovered by the reverse direction", wrong)
}
