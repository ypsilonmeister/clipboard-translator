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
	d := Direction{Source: "en", Target: "ja"}
	if !LeftUntranslated(d, src, "we don't and can’t 止まる") {
		t.Error("expected kept contractions to be detected as untranslated")
	}
	// Four words dropped, four kept in a row. Only the longer translation
	// increases the number of Japanese characters beyond the original three.
	if LeftUntranslated(d, src, "we don't and can’t 止まる テスト") {
		t.Error("expected short quote in translated prose to be ignored")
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
	if rows != 167 || wantTrue != 14 {
		t.Fatalf("unexpected dataset size: rows=%d wantTrue=%d", rows, wantTrue)
	}
}

// Issue #205, revision 2, appendix A. All 16 pass the original 50% test.
func TestLeftUntranslatedShortQuotes(t *testing.T) {
	cases := []struct {
		id             string
		d              Direction
		source, output string
		want           bool
	}{
		{"SYN-C1", Direction{Source: "en", Target: "ja"},
			"Use git add and git commit and git push for the 変更 today.",
			"本日の変更には、git add、git commit、git push を使用してください。", false},
		{"SYN-C2", Direction{Source: "en", Target: "ja"},
			"git status and git diff and git log work for the 本番 check.",
			"本番確認には git status、git diff、git log が使えます。", false},
		{"SYN-C3", Direction{Source: "en", Target: "ja"},
			"Before the 検証 step, please execute docker compose up and docker compose down.",
			"検証ステップの前に、docker compose up、docker compose down を実行してください。", false},
		{"SYN-C4", Direction{Source: "en", Target: "zh-hans"},
			"Please run npm ci and npm run lint and npm run test for this 版本.",
			"请为此版本运行 npm ci、npm run lint 和 npm run test。", false},
		{"SYN-C5", Direction{Source: "en", Target: "ko"},
			"Use make clean and make build and make test on the 서버 today.",
			"오늘 서버에서 make clean, make build, make test 를 사용해 보세요.", false},
		{"SYN-C6", Direction{Source: "en", Target: "ru"},
			"Run cargo fmt and cargo clippy and cargo test before the релиз build.",
			"Выполните cargo fmt, cargo clippy и cargo test перед сборкой релиз.", false},
		{"SYN-C7", Direction{Source: "de", Target: "ja"},
			"Bitte nutze git fetch und git rebase und git push für diese 変更 heute.",
			"本日のこの変更には、git fetch、git rebase、git push を使用してください。", false},
		{"SYN-C8", Direction{Source: "en", Target: "ja"},
			"please run `git add` and `git commit` and `git push` for this 変更.",
			"この変更に `git add`、`git commit`、`git push` を実行してください。", false},
		{"SYN-C9", Direction{Source: "en", Target: "ru"},
			"Use go fmt and git push origin main after main.go for the тест today.",
			"Для теста сегодня используйте go fmt main.go git push origin main.", false},
		{"SYN-D1", Direction{Source: "en", Target: "ja"},
			"Please check the database schema and update the server settings after the 変更 today.",
			"本日の変更後に、check the database schema and update the server settings を確認してください。", true},
		{"SYN-D2", Direction{Source: "en", Target: "ru"},
			"After the релиз today, we don't and can’t stop running the server.",
			"После релиза сегодня, we don't and can’t stop running сервер.", true},
		{"SYN-D3", Direction{Source: "en", Target: "ja"},
			"Run git add and git commit for 変更.",
			"変更のために git add と git commit を実行してください。", true},
		{"SYN-D4", Direction{Source: "en", Target: "ja"},
			"Please run docker compose exec web python manage migrate after the 起動 finishes.",
			"起動完了後、docker compose exec web python manage migrate を実行してください。", true},
		{"SYN-D5", Direction{Source: "en", Target: "ja"},
			"Use git add and git commit and git push for the 変更 today.",
			"変更: git add、git commit、git push", true},
		{"SYN-D6", Direction{Source: "en", Target: "ru"},
			"Сначала сделай git fetch and then git rebase and git push на сервере",
			"Сначала выполните git fetch, а затем git rebase и git push на сервере", true},
		{"SYN-D7", Direction{Source: "en", Target: "ko"},
			"배포하기 전에 make clean and make build and make test 확인합니다",
			"배포하기 전에 make clean과 make build, 그리고 make test를 확인합니다.", true},
	}
	for _, tc := range cases {
		t.Run(tc.id, func(t *testing.T) {
			if got := LeftUntranslated(tc.d, tc.source, tc.output); got != tc.want {
				t.Errorf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestLeftUntranslatedDroppedWords(t *testing.T) {
	d := Direction{Source: "en", Target: "ja"}
	const commands = "npm run build and git push for today 変更"
	const out = "本日の変更には npm run build、git push を使用"
	for _, tc := range []struct {
		name, src, output string
		want              bool
	}{
		{"three", commands, out, true},
		{"four", "use " + commands, out, false},
		{"repeat", "and " + commands, out, true},
		{"consumed run", "Run " + commands, out, false},
		{"extra run", "Run " + commands, out + " run", true},
		{"mixed case remainder", "Run " + commands, out + " (rUN)", true},
		{"one remainder for two", "Run! Run " + commands, out + " Run", false},
		{"attached target", "Run " + commands, out + " Runを", false},
		{"digit", "Run " + commands, out + " Run2", false},
		{"kept name", "Docker " + commands, out + " Docker", true},
		{"translated name", "Tokyo " + commands, out + " 東京", false},
		{"one rune", "I " + commands, out, true},
		{"acronym", "API " + commands, out, true},
		{"noninitial", "変更、Run " + commands, out, true},
		{"hyphen", "「Re-run」" + commands, out, false},
		{"contraction", "Don’t " + commands, out + " don’t", true},
		{"title cannot raise retention", "Run git add and then test 変更", "Run git add 変更", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := LeftUntranslated(d, tc.src, tc.output); got != tc.want {
				t.Errorf("got %v, want %v", got, tc.want)
			}
		})
	}
	for _, end := range []string{".", "!", "?", ".\")", "?’", "。", "！", "？", "。」"} {
		if LeftUntranslated(d, "変更"+end+" Use "+commands, out) {
			t.Errorf("missed sentence start after %q", end)
		}
	}
}

func TestLeftUntranslatedKeptRuns(t *testing.T) {
	d := Direction{Source: "en", Target: "ja"}
	const src = "please use git push origin main and git log today 変更"
	check := func(output string, want bool) {
		t.Helper()
		if got := LeftUntranslated(d, src, "変更後に "+output); got != want {
			t.Errorf("%q: got %v, want %v", output, got, want)
		}
	}
	check("git push origin main、git log", false)
	check("git push origin main git、log", true)
	check("git push origin main main、git log", true) // kept set, not multiset
	check("git push\t origin\nmain\u3000git log", true)
	for _, r := range "、。，；：？！・「」『』（）［］｛｝【】〔〕《》〈〉“”" {
		check("git push origin main"+string(r)+"git log", false)
	}
	for _, r := range ",.;:!?()[]{}\"`" {
		check("git push origin main"+string(r)+" git log", false)
		check("git push origin main "+string(r)+"git log", false)
	}
	for _, sep := range []string{"main.go", "example.com", "--flag", "—", "https://example.com", "go2", "logを", "other"} {
		check("git push origin main "+sep+" git log", false)
	}
	for _, r := range "'’-" {
		check("git push origin main"+string(r)+" git log", true)
	}
}

func TestLeftUntranslatedTargetGrowth(t *testing.T) {
	d := Direction{Source: "en", Target: "ru"}
	const src = "please use git push and git log today тест"
	for _, tc := range []struct {
		target string
		want   bool
	}{
		{"готово", true},  // more characters only
		{"да да", true},   // more units only
		{"да、нет", false}, // both grew
	} {
		if got := LeftUntranslated(d, src, "git push, git log "+tc.target); got != tc.want {
			t.Errorf("%q: got %v, want %v", tc.target, got, tc.want)
		}
	}
}
