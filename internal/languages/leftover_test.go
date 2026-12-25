package languages

import (
	"bufio"
	"encoding/json"
	"os"
	"reflect"
	"testing"
)

func TestLeftUntranslatedGuards(t *testing.T) {
	const mixedEnRu = "npm run build и потом npm run test"
	const echoEnRu = "npm run build, а затем npm run test"
	cases := []struct {
		name           string
		d              Direction
		source, output string
	}{
		{"target-only", Direction{Source: "", Target: "ja"}, "npm run build and then npm run test 日本語", "npm run build and then npm run test"},
		{"empty target", Direction{Source: "en", Target: ""}, mixedEnRu, echoEnRu},
		{"both empty", Direction{}, mixedEnRu, echoEnRu},
		{"unknown source", Direction{Source: "xx", Target: "ru"}, mixedEnRu, echoEnRu},
		{"unknown target", Direction{Source: "en", Target: "xx"}, mixedEnRu, echoEnRu},
		{"type R ja->en", Direction{Source: "ja", Target: "en"}, "I love 寿司", "I love sushi"},
		{"type R ru->en", Direction{Source: "ru", Target: "en"}, "you learned how to write тоска covid19", "you learned how to write longing for covid19"},
		{"type R zh-hans->en", Direction{Source: "zh-hans", Target: "en"}, "npm run build 之后再 npm run test", "npm run build followed by npm run test"},
		{"type R ko->en", Direction{Source: "ko", Target: "en"}, "we run build and test today 안녕하세요", "we run build and test today hello"},
		{"non-latin pair ja->ko", Direction{Source: "ja", Target: "ko"}, "npm run build and then npm run test テスト", "npm run build and then npm run test 테스트"},
		{"non-latin pair ja->zh-hans", Direction{Source: "ja", Target: "zh-hans"}, "npm run build and then npm run test テスト", "npm run build and then npm run test 测试"},
		{"non-latin pair zh-hans->ja", Direction{Source: "zh-hans", Target: "ja"}, "npm run build and then npm run test 测试", "npm run build and then npm run test テスト"},
		{"latin->latin", Direction{Source: "en", Target: "de"}, "npm run build and then npm run test", "npm run build und dann npm run test"},
		{"latin only input", Direction{Source: "en", Target: "ru"}, "npm run build and then npm run test", "npm run build and then npm run test done"},
		{"non-latin only input", Direction{Source: "en", Target: "ru"}, "это просто тест без латиницы", "this is just a test without latin"},
		{"exact echo", Direction{Source: "en", Target: "ru"}, mixedEnRu, mixedEnRu},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if LeftUntranslated(tc.d, tc.source, tc.output) {
				t.Errorf("LeftUntranslated(%+v, %q, %q) = true, want false", tc.d, tc.source, tc.output)
			}
		})
	}
}

func TestLeftUntranslatedDelimiters(t *testing.T) {
	const cjkDelims = "、。，；：？！・「」『』（）［］｛｝【】〔〕《》〈〉“”"
	for _, r := range cjkDelims {
		src := "alpha" + string(r) + "beta" + string(r) + "gamma" + string(r) + "delta" + string(r) + "epsilon" + string(r) + "日本語"
		got := proseLatinWords(src, "ja")
		want := []string{"alpha", "beta", "gamma", "delta", "epsilon"}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("delimiter %q (U+%04X): proseLatinWords = %v, want %v", string(r), r, got, want)
		}
	}
	// Apostrophes (U+0027 and U+2019) must not split contractions.
	src := "we don't and can\u2019t stop running\u3000tests\tnow\n日本語"
	got := proseLatinWords(src, "ja")
	want := []string{"we", "don't", "and", "can\u2019t", "stop", "running", "tests", "now"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("contractions/whitespace: got %v, want %v", got, want)
	}
	if !LeftUntranslated(Direction{Source: "en", Target: "ja"}, src, "we don't and can\u2019t 止まる テスト") {
		t.Error("expected kept contractions to be detected as untranslated")
	}
}

func TestLeftUntranslatedExclusions(t *testing.T) {
	src := "--verbose -v https://example.com src/main.go example.com main.go a@b.com @user #go " +
		"30s 60s 10x 4K 90s 2nd 5pm 3d " +
		"buildを テスト " +
		"Docker PostgreSQL API app.js " +
		"привет " +
		"alpha beta gamma delta epsilon"
	got := proseLatinWords(src, "ja")
	want := []string{"alpha", "beta", "gamma", "delta", "epsilon"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("proseLatinWords = %v, want %v", got, want)
	}

	// Digit tokens and non-prose tokens must not inflate denominator or numerator.
	d := Direction{Source: "en", Target: "ru"}
	if LeftUntranslated(d, "alpha beta gamma delta 30s 60s 10x 4K 90s 2nd 5pm 3d привет", "alpha beta gamma delta 30s 60s 10x 4K 90s 2nd 5pm 3d ok") {
		t.Error("expected <5 prose words after digit exclusion to return false")
	}
	if !LeftUntranslated(d, "npm run build and then npm run test не работает 30s", "npm run build, а затем npm run test не работает 30 сек") {
		t.Error("expected C86-like case (6/8 prose words kept) to return true")
	}
}

func TestLeftUntranslatedMinProseWords(t *testing.T) {
	d := Direction{Source: "en", Target: "ru"}
	cases := []struct {
		name, src, out string
		want           bool
	}{
		{"flag padded", "Add --verbose --force --quiet --debug --all to the команда today.", "Add --verbose --force --quiet --debug --all to the team today.", false},
		{"four prose words kept", "one two three four привет", "one two three four да", false},
		{"product list", "Docker PostgreSQL Kubernetes Redis Kafka in the проект", "Docker PostgreSQL Kubernetes Redis Kafka in the project", false},
		{"five prose words three kept", "alpha beta gamma delta epsilon привет", "alpha beta gamma переведено", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := LeftUntranslated(d, tc.src, tc.out); got != tc.want {
				t.Errorf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestLeftUntranslatedThresholdAndMultiset(t *testing.T) {
	d := Direction{Source: "en", Target: "ru"}
	cases := []struct {
		name, src, out string
		want           bool
	}{
		{"2 of 5", "one two three four five тест", "one two готово", false},
		{"3 of 5", "one two three four five тест", "one two three готово", true},
		{"2 of 6", "one two three four five six тест", "one two готово", false},
		{"3 of 6 exact 50%", "one two three four five six тест", "one two three готово", true},
		{"duplicate shortfall", "run run run run run тест", "run run готово", false},
		{"duplicate meets 3 of 5", "run run run run run тест", "run run run готово", true},
		{"extra output duplicates capped", "alpha beta gamma delta epsilon тест", "alpha alpha alpha alpha alpha готово", false},
		{"punctuation-only echo caught", "alpha beta gamma delta epsilon тест.", "alpha beta gamma delta epsilon тест!", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := LeftUntranslated(d, tc.src, tc.out); got != tc.want {
				t.Errorf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestLeftUntranslatedRegression(t *testing.T) {
	f, err := os.Open("testdata/left_untranslated.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	rows, wantTrue := 0, 0
	for sc.Scan() {
		rows++
		var tc struct {
			ID       string
			Group    string
			Source   string
			Target   string
			Input    string
			Output   string
			Expected bool
		}
		if err := json.Unmarshal(sc.Bytes(), &tc); err != nil {
			t.Fatalf("row %d: %v", rows, err)
		}
		if tc.Expected {
			wantTrue++
		}
		got := LeftUntranslated(Direction{Source: tc.Source, Target: tc.Target}, tc.Input, tc.Output)
		if got != tc.Expected {
			t.Errorf("%s (%s %s->%s): got %v, want %v | %q -> %q", tc.ID, tc.Group, tc.Source, tc.Target, got, tc.Expected, tc.Input, tc.Output)
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	if rows < 30 || wantTrue != 4 {
		t.Fatalf("unexpected dataset size: rows=%d wantTrue=%d", rows, wantTrue)
	}
}
