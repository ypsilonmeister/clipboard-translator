package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ypsilonmeister/clipboard-translator/internal/config"
	"github.com/ypsilonmeister/clipboard-translator/internal/languages"
	"github.com/ypsilonmeister/clipboard-translator/internal/platform"
	"github.com/ypsilonmeister/clipboard-translator/internal/settings"
	"github.com/ypsilonmeister/clipboard-translator/internal/textstruct"
)

type againRequest struct{ source, target, content string }

func (r againRequest) direction() languages.Direction {
	return languages.Direction{Source: r.source, Target: r.target}
}

// againApp is an app whose model tags its answer with the requested direction:
// "[en>ja] text". answer, when set, replaces that.
type againApp struct {
	*app
	t        *testing.T
	tray     *fakeTray
	cb       *testClipboard
	pastes   *int
	captures int

	mu       sync.Mutex
	requests []againRequest
	answer   func(againRequest) string
}

func tagged(r againRequest) string { return "[" + r.source + ">" + r.target + "] " + r.content }

func newAgainApp(t *testing.T, p config.Profile) *againApp {
	t.Helper()
	a, tray, cb, pastes, _ := uxApp(t)
	f := &againApp{app: a, t: t, tray: tray, cb: cb, pastes: pastes, answer: tagged}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var m struct {
			Messages []struct{ Content string }
			Kwargs   map[string]string `json:"chat_template_kwargs"`
		}
		if err := json.NewDecoder(r.Body).Decode(&m); err != nil || len(m.Messages) == 0 {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		req := againRequest{m.Kwargs["source_lang"], m.Kwargs["target_lang"], m.Messages[0].Content}
		f.mu.Lock()
		f.requests = append(f.requests, req)
		answer := f.answer
		f.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": answer(req)}}}})
	}))
	t.Cleanup(srv.Close)
	a.endpoint = srv.URL
	if p.Hotkey == "" {
		p.Hotkey = "Ctrl+Alt+E"
	}
	a.conf.Profiles = []config.Profile{p}
	return f
}

func jaEn() config.Profile { return config.Profile{Languages: []string{"ja", "en"}} }

func (f *againApp) setAnswer(answer func(againRequest) string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.answer = answer
}

func (f *againApp) sent() []againRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]againRequest(nil), f.requests...)
}

func (f *againApp) wait() {
	f.t.Helper()
	for {
		select {
		case res := <-f.results:
			current := res.generation == f.generation // a cancelled request answers too
			f.handleResult(res)
			if current {
				return
			}
		case <-time.After(10 * time.Second):
			f.t.Fatal("no result")
		}
	}
}

// press runs the hotkey on a selection; the copy leaves it on the clipboard.
func (f *againApp) press(text string) {
	f.t.Helper()
	f.capture = func(platform.Clipboard, uintptr) (string, bool, error) {
		f.captures++
		f.cb.text = text
		return text, true, nil
	}
	f.startTranslation(0)
	if f.translating {
		f.wait()
	}
}

func (f *againApp) again() {
	f.t.Helper()
	f.handleCommand(cmdRetranslate)
	if !f.translating {
		f.t.Fatalf("Translate again did not start; status %q", f.tray.status)
	}
	f.wait()
}

func (f *againApp) item() platform.MenuItem {
	f.t.Helper()
	items := f.buildMenu()
	for i, it := range items {
		if it.ID == cmdRetranslate {
			if !strings.HasPrefix(items[i+1].Label, "Recent translations") {
				f.t.Errorf("Translate again must be directly above Recent translations, found %q", items[i+1].Label)
			}
			return it
		}
	}
	f.t.Fatal("Translate again must always be in the menu")
	return platform.MenuItem{}
}

func (f *againApp) wantItem(label string, enabled bool) {
	f.t.Helper()
	if it := f.item(); it.Label != label || it.Disabled == enabled {
		f.t.Errorf("menu item = %q (disabled %v), want %q (enabled %v)", it.Label, it.Disabled, label, enabled)
	}
}

// wantIgnored checks that the command does nothing at all.
func (f *againApp) wantIgnored() {
	f.t.Helper()
	generation, sent, text := f.generation, len(f.sent()), f.cb.text
	f.handleCommand(cmdRetranslate)
	if f.generation != generation || len(f.sent()) != sent || f.cb.text != text {
		f.t.Error("a disabled Translate again must not touch anything")
	}
}

func (f *againApp) clearOffered() bool {
	for _, it := range f.buildMenu() {
		if strings.HasPrefix(it.Label, "Recent translations") {
			for _, sub := range it.Sub {
				if sub.ID == cmdHistoryClear {
					return true
				}
			}
		}
	}
	return false
}

// Every wrongly guessed row of #205 ends with the right translation on the
// clipboard, from the stored text: the selection is not read again.
func TestRetranslateRecoversKnownWrongRows(t *testing.T) {
	for _, tc := range []struct {
		name, input string
		pair        []string
		want        languages.Direction
		echoFirst   bool
	}{
		{"row 5", "I hope you are well, 田中さん.", []string{"ja", "en"}, languages.Direction{Source: "en", Target: "ja"}, false},
		{"row 6", "I love 寿司", []string{"ja", "en"}, languages.Direction{Source: "en", Target: "ja"}, false},
		{"row 10", "npm run build и потом npm run test", []string{"en", "ru"}, languages.Direction{Source: "ru", Target: "en"}, false},
		{"row 11", "npm run build 之后再 npm run test", []string{"en", "zh-hans"}, languages.Direction{Source: "zh-hans", Target: "en"}, false},
		{"row 11 after an echo", "npm run build 之后再 npm run test", []string{"en", "zh-hans"}, languages.Direction{Source: "zh-hans", Target: "en"}, true},
		{"corpus row 56", "you learned how to write тоска covid19", []string{"en", "ru"}, languages.Direction{Source: "en", Target: "ru"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newAgainApp(t, config.Profile{Languages: tc.pair})
			if tc.echoFirst {
				f.setAnswer(func(r againRequest) string { return r.content })
			}
			f.press(tc.input)
			if tc.echoFirst && f.cb.text != tc.input {
				t.Fatalf("precondition: an echo leaves the source, got %q", f.cb.text)
			}
			f.setAnswer(tagged)
			f.again()
			sent := f.sent()
			wrong, _ := tc.want.Reversed()
			if len(sent) != 2 || sent[0].direction() != wrong || sent[1].direction() != tc.want {
				t.Fatalf("requests = %+v", sent)
			}
			if want := "[" + tc.want.Source + ">" + tc.want.Target + "] " + tc.input; f.cb.text != want {
				t.Fatalf("clipboard = %q, want %q", f.cb.text, want)
			}
			if f.captures != 1 {
				t.Fatalf("the selection was read %d times, want once", f.captures)
			}
			label := languages.Name(tc.want.Source) + " → " + languages.Name(tc.want.Target)
			if want := "Clipboard Translator - translated again (" + label + "); ready (" + platform.PasteShortcut() + ")"; f.tray.status != want {
				t.Fatalf("status = %q, want %q", f.tray.status, want)
			}
			if progress := strings.Join(f.tray.statuses, "\n"); !strings.Contains(progress, "translating again ("+label+")... (0s)") {
				t.Fatalf("no progress status in %q", progress)
			}
		})
	}
}

func TestRetranslateCleansTheRawTextForTheNewLanguage(t *testing.T) {
	raw := "これは長い文章の途中で改行されている例であり、二行目に続いて\nいることを確認するためのテキストで、さらに三行目にも続いてい\nるため、整形の結果は言語によって変わります。"
	ja, en := textstruct.CleanSpuriousNewlines(raw, "ja"), textstruct.CleanSpuriousNewlines(raw, "en")
	if ja == en || ja == raw {
		t.Fatalf("precondition: the cleanup must depend on the language: %q / %q", ja, en)
	}
	p := jaEn()
	p.CleanupNewlines = config.CleanupNewlinesAuto
	f := newAgainApp(t, p)
	f.press(raw)
	f.again()
	if sent := f.sent(); len(sent) != 2 || sent[0].content != ja || sent[1].content != en {
		t.Fatalf("prompts = %+v", sent)
	}
	if items := f.hist.Items(); items[0].Source != raw {
		t.Fatalf("history source = %q, want the raw text", items[0].Source)
	}
}

func TestRetranslateUsesTheBudgetOfTheNewTarget(t *testing.T) {
	var b strings.Builder
	for i := 0; i < 30; i++ {
		b.WriteString("This is one more plain sentence about nothing in particular. ")
	}
	text := strings.TrimSpace(b.String())
	f := newAgainApp(t, config.Profile{Languages: []string{"en", "ta"}, CleanupNewlines: config.CleanupNewlinesOff})
	f.setAnswer(func(r againRequest) string { return "answer in " + r.target })
	plan := func(target string) (texts []string) {
		tasks, _ := planChunks(text, targetBudget(chunkBudget(f.conf.MaxChars), target))
		for _, task := range tasks {
			texts = append(texts, task.text)
		}
		return texts
	}
	first, second := plan("ta"), plan("en")
	if len(first) <= len(second) || len(second) < 2 {
		t.Fatalf("precondition: ta needs more chunks than en, got %d and %d", len(first), len(second))
	}
	f.conf.MaxChars = max(f.conf.MaxChars, len(text))
	f.press(text)
	f.again()
	var got [2][]string
	for _, r := range f.sent() {
		if r.target == "ta" {
			got[0] = append(got[0], r.content)
		} else {
			got[1] = append(got[1], r.content)
		}
	}
	if !reflect.DeepEqual(got[0], first) || !reflect.DeepEqual(got[1], second) {
		t.Fatalf("chunks: %d to ta (want %d), %d to en (want %d)", len(got[0]), len(first), len(got[1]), len(second))
	}
}

func TestRetranslateProgressNamesTheChunk(t *testing.T) {
	f := newAgainApp(t, jaEn())
	f.press("I love 寿司")
	f.handleCommand(cmdRetranslate)
	f.onProgress(translationProgress{generation: f.generation, chunkIndex: 2, totalChunks: 5})
	if want := "Clipboard Translator - translating again (English → Japanese), chunk 2 of 5... (0s)"; f.tray.status != want {
		t.Fatalf("status = %q, want %q", f.tray.status, want)
	}
	f.wait()
	f.press("I love 寿司") // an ordinary job must not inherit the label
	if f.againLabel != "" || strings.Contains(f.tray.status, "again") {
		t.Fatalf("label %q, status %q", f.againLabel, f.tray.status)
	}
	f.handleCommand(cmdRetranslate)
	f.handleCommand(cmdCancel)
	if f.againLabel != "" {
		t.Fatal("cancel must clear the label")
	}
}

// guardClipboard fails the test on any access once it is closed.
type guardClipboard struct {
	*testClipboard
	t      *testing.T
	closed bool
}

func (c *guardClipboard) Read() (string, error) {
	if c.closed {
		c.t.Error("the clipboard was read")
	}
	return c.testClipboard.Read()
}

func (c *guardClipboard) ReplaceIfUnchanged(old, s string) (bool, error) {
	if c.closed {
		c.t.Error("the clipboard was compared or written")
	}
	return c.testClipboard.ReplaceIfUnchanged(old, s)
}

func TestRetranslateClipboardGuard(t *testing.T) {
	const text = "I love 寿司"
	t.Run("bilingual result is replaced, with the options of the first job", func(t *testing.T) {
		p := jaEn()
		p.Output = config.OutputBilingual
		f := newAgainApp(t, p)
		f.press(text)
		if want := text + "\n[ja>en] " + text; f.cb.text != want {
			t.Fatalf("precondition: clipboard = %q", f.cb.text)
		}
		f.conf.Profiles[0] = config.Profile{Hotkey: "Ctrl+Alt+E", Target: "ko"} // edited in Settings meanwhile
		f.again()
		if want := text + "\n[en>ja] " + text; f.cb.text != want {
			t.Fatalf("clipboard = %q, want %q", f.cb.text, want)
		}
	})
	t.Run("newer copy is kept", func(t *testing.T) {
		f := newAgainApp(t, jaEn())
		f.press(text)
		f.cb.text = "copied by the user"
		f.again()
		if f.cb.text != "copied by the user" || f.hist.Items()[0].Translated != "[en>ja] "+text {
			t.Fatalf("clipboard=%q history=%+v", f.cb.text, f.hist.Items())
		}
		if !strings.Contains(f.tray.lastNote(), "Your new clipboard text was kept") {
			t.Fatalf("note = %q", f.tray.lastNote())
		}
	})
	t.Run("the source back on the clipboard is a newer copy", func(t *testing.T) {
		f := newAgainApp(t, jaEn())
		f.press(text)
		f.cb.text = text
		f.again()
		if f.cb.text != text {
			t.Fatalf("clipboard = %q", f.cb.text)
		}
	})
	for _, now := range []string{"", "something else"} {
		t.Run("unknown content is never touched, clipboard "+now, func(t *testing.T) {
			f := newAgainApp(t, jaEn())
			f.cb.err = errors.New("clipboard is locked")
			f.press(text)
			f.cb.err = nil
			f.cb.text = now
			f.app.cb = &guardClipboard{testClipboard: f.cb, t: t, closed: true}
			f.again()
			if f.cb.text != now || f.cb.writes != 0 || f.hist.Items()[0].Translated != "[en>ja] "+text {
				t.Fatalf("clipboard=%q writes=%d history=%+v", f.cb.text, f.cb.writes, f.hist.Items())
			}
			if !strings.Contains(f.tray.lastNote(), "Recent translations") {
				t.Fatalf("note = %q", f.tray.lastNote())
			}
		})
	}
	t.Run("the same text again is a success", func(t *testing.T) {
		f := newAgainApp(t, jaEn())
		f.setAnswer(func(againRequest) string { return "same" })
		f.press(text)
		f.again()
		if f.cb.text != "same" || !strings.Contains(f.tray.status, "translated again") || len(f.tray.notes) != 0 {
			t.Fatalf("clipboard=%q status=%q notes=%q", f.cb.text, f.tray.status, f.tray.notes)
		}
	})
}

func TestRetranslateNeverPastes(t *testing.T) {
	const text = "I love 寿司"
	advice := "Translated again (English → Japanese) and copied. The earlier translation was already pasted: undo it in that app (" +
		platform.UndoShortcut() + "), then paste (" + platform.PasteShortcut() + ")."

	t.Run("after a paste", func(t *testing.T) {
		f := newAgainApp(t, jaEn())
		f.conf.AutoPaste, f.conf.NotifyOnComplete = true, false
		f.press(text)
		if *f.pastes != 1 || len(f.tray.notes) != 0 {
			t.Fatalf("precondition: pastes=%d notes=%q", *f.pastes, f.tray.notes)
		}
		f.again()
		if *f.pastes != 1 {
			t.Fatalf("pastes = %d, want only the first", *f.pastes)
		}
		if len(f.tray.notes) != 1 || f.tray.lastNote() != advice || f.tray.lastError() {
			t.Fatalf("notes = %q, want %q", f.tray.notes, advice)
		}
		if o := f.tray.lastOpts(); o.Kind != platform.NoticeNotify || o.Origin != platform.OriginOther {
			t.Fatalf("notice options = %+v", o)
		}
		// The app cannot see an undo, so the advice comes again.
		f.again()
		if *f.pastes != 1 || !strings.Contains(f.tray.lastNote(), "(Japanese → English) and copied. The earlier translation was already pasted") {
			t.Fatalf("pastes=%d note=%q", *f.pastes, f.tray.lastNote())
		}
		// A new ordinary job starts from its own paste state.
		f.conf.AutoPaste = false
		f.press(text)
		n := len(f.tray.notes)
		f.again()
		if len(f.tray.notes) != n {
			t.Fatalf("unexpected note %q", f.tray.lastNote())
		}
	})
	for _, failed := range []bool{true, false} {
		t.Run(map[bool]string{true: "after a failed paste", false: "auto-paste off"}[failed], func(t *testing.T) {
			f := newAgainApp(t, jaEn())
			f.conf.AutoPaste, f.conf.NotifyOnComplete = failed, true
			f.app.paste = func(uintptr) error { *f.pastes++; return errors.New("keys held") }
			f.press(text)
			tried := *f.pastes
			f.again()
			_, want := platform.CompletionNotification()
			if f.tray.lastNote() != want || *f.pastes != tried {
				t.Fatalf("note=%q pastes=%d (before %d)", f.tray.lastNote(), *f.pastes, tried)
			}
		})
	}
}

func TestRetranslateEcho(t *testing.T) {
	const text = "I love 寿司"
	f := newAgainApp(t, jaEn())
	f.press(text)
	first := f.cb.text
	f.setAnswer(func(r againRequest) string { return r.content })
	f.again()
	if want := "Clipboard Translator - translating again returned the source text; the clipboard was not changed"; f.tray.status != want {
		t.Fatalf("status = %q, want %q", f.tray.status, want)
	}
	if f.cb.text != first {
		t.Fatalf("clipboard = %q, want the first translation", f.cb.text)
	}
	f.wantItem("Translate again as Japanese → English", true)
	// The clipboard still holds the first translation, and that is replaced.
	f.setAnswer(func(r againRequest) string { return "second " + tagged(r) })
	f.again()
	if want := "second [ja>en] " + text; f.cb.text != want {
		t.Fatalf("clipboard = %q, want %q", f.cb.text, want)
	}
}

func TestRetranslateTwiceReturnsToTheFirstDirection(t *testing.T) {
	const text = "I love 寿司"
	f := newAgainApp(t, jaEn())
	f.press(text)
	first := f.cb.text
	f.wantItem("Translate again as English → Japanese", true)
	f.again()
	f.wantItem("Translate again as Japanese → English", true)
	f.again()
	if f.cb.text != first {
		t.Fatalf("clipboard = %q, want %q", f.cb.text, first)
	}
}

func TestRetranslateEligibility(t *testing.T) {
	const text = "I love 寿司"
	const other = "Translate again the other way"
	t.Run("no job, then Clear history", func(t *testing.T) {
		f := newAgainApp(t, jaEn())
		f.wantItem(other, false)
		f.wantIgnored()
		f.press(text)
		f.wantItem("Translate again as English → Japanese", true)
		f.handleCommand(cmdHistoryClear)
		f.wantItem(other, false)
		f.wantIgnored()
	})
	t.Run("target-only", func(t *testing.T) {
		f := newAgainApp(t, config.Profile{Target: "ja"})
		f.press(text)
		f.wantItem(other+" (pair hotkeys only)", false)
		f.wantIgnored()
	})
	for _, action := range []string{config.ActionTidy, config.ActionTelephone} {
		t.Run(action, func(t *testing.T) {
			f := newAgainApp(t, jaEn())
			f.press(text)
			f.cb.text = "ＡＢＣ"
			f.handleResult(result{original: "ＡＢＣ", translated: "ABC", generation: pending(f.app), action: action,
				direction: languages.Direction{Source: "ja", Target: "en"}})
			f.wantItem(other, false)
			f.wantIgnored()
			if f.lastJob.holdsText() || f.lastJob.source != "" || f.lastJob.clipboardHolds != "" {
				t.Errorf("an ineligible job must not keep text: %+v", *f.lastJob)
			}
		})
	}
	t.Run("busy", func(t *testing.T) {
		f := newAgainApp(t, jaEn())
		f.press(text)
		for name, set := range map[string]func(bool){
			"translating": func(on bool) { f.translating = on },
			"capturing": func(on bool) {
				f.capturing = nil
				if on {
					f.capturing = &pendingCapture{}
				}
			},
			"pending write": func(on bool) {
				f.pendingResult = nil
				if on {
					f.pendingResult = &result{}
				}
			},
		} {
			set(true)
			t.Log(name)
			f.wantItem("Translate again as English → Japanese", false)
			f.wantIgnored()
			set(false)
		}
		if f.safeWhileBusy(cmdRetranslate) {
			t.Error("it can load the model, so it must wait for the main loop")
		}
	})
	t.Run("API job", func(t *testing.T) {
		f := newAgainApp(t, jaEn())
		f.press(text)
		before := *f.lastJob
		reply := make(chan settings.Reply, 1)
		f.apiReply = reply
		f.handleResult(result{original: "Hello", translated: "こんにちは", generation: pending(f.app), direction: languages.Direction{Source: "en", Target: "ja"}})
		if rep := <-reply; rep.Translation != "こんにちは" {
			t.Fatalf("reply = %+v", rep)
		}
		if !reflect.DeepEqual(*f.lastJob, before) {
			t.Fatal("an API job must leave the last job alone")
		}
	})
}

func TestRetranslateKeepsTheLastJobWhenNothingFinished(t *testing.T) {
	const text = "I love 寿司"
	f := newAgainApp(t, jaEn())
	f.press(text)
	before := *f.lastJob
	check := func(what string) {
		t.Helper()
		if f.lastJob == nil || !reflect.DeepEqual(*f.lastJob, before) {
			t.Fatalf("%s must keep the last job", what)
		}
	}
	f.press("https://example.com/")
	check("a skip")
	f.handleResult(result{original: "x", generation: pending(f.app), err: errors.New("server error")})
	check("an error")
	f.handleCommand(cmdRetranslate)
	f.handleCommand(cmdCancel)
	select { // the cancelled request may still answer
	case res := <-f.results:
		f.handleResult(res)
	case <-time.After(5 * time.Second):
	}
	check("a cancel")
	if f.cb.text != text { // the skipped press left its own text; restore what the job wrote
		f.cb.text = before.clipboardHolds
	}
	f.again()
	if f.cb.text != "[en>ja] "+text {
		t.Fatalf("clipboard = %q", f.cb.text)
	}
}

func TestRetranslateIsSupersededByAHotkey(t *testing.T) {
	f := newAgainApp(t, jaEn())
	f.press("I love 寿司")
	block := make(chan struct{})
	f.setAnswer(func(r againRequest) string {
		if r.source == "en" {
			<-block
		}
		return tagged(r)
	})
	defer close(block)
	f.handleCommand(cmdRetranslate)
	stale := f.generation
	f.press("こんにちは")
	if f.generation == stale || f.cb.text != "[ja>en] こんにちは" {
		t.Fatalf("clipboard = %q", f.cb.text)
	}
	f.handleResult(result{original: "I love 寿司", translated: "late", generation: stale, retranslation: &retranslation{expect: f.cb.text, expectKnown: true}})
	if f.cb.text != "[ja>en] こんにちは" || f.lastJob.source != "こんにちは" {
		t.Fatalf("a stale result was used: clipboard=%q", f.cb.text)
	}
}

func TestRetranslateLoadsAnUnloadedModel(t *testing.T) {
	f := newAgainApp(t, jaEn())
	f.press("I love 寿司")
	f.modelUnloaded = true
	f.again()
	if !f.sup.Running() || f.modelUnloaded || f.cb.text != "[en>ja] I love 寿司" {
		t.Fatalf("running=%v unloaded=%v clipboard=%q", f.sup.Running(), f.modelUnloaded, f.cb.text)
	}
}

func TestRetranslatePendingWrite(t *testing.T) {
	for _, timeout := range []bool{false, true} {
		t.Run(map[bool]string{false: "completes", true: "times out"}[timeout], func(t *testing.T) {
			f := newAgainApp(t, jaEn())
			f.press("I love 寿司")
			first := f.cb.text
			cb := &asyncDesktopClipboard{testClipboard: f.cb, writePending: true}
			f.app.cb = cb
			now := time.Now()
			f.now = func() time.Time { return now }
			f.again()
			if f.pendingResult == nil || f.lastJob.direction.Source != "ja" {
				t.Fatal("a pending write is not a finished job")
			}
			if timeout {
				now = now.Add(9 * time.Second)
				f.tickClipboard()
				if f.cb.text != first || f.lastJob.clipboardKnown || f.lastJob.direction.Source != "en" || !strings.Contains(f.tray.lastNote(), "timed out") {
					t.Fatalf("clipboard=%q lastJob=%+v note=%q", f.cb.text, *f.lastJob, f.tray.lastNote())
				}
				return
			}
			f.cb.text = "copied meanwhile"
			cb.writePending = false
			f.tickClipboard()
			if f.cb.text != "copied meanwhile" || f.pendingResult != nil {
				t.Fatalf("the guard must survive the retry, clipboard=%q", f.cb.text)
			}
			f.cb.text = first
			f.lastJob.clipboardHolds, f.lastJob.clipboardKnown = first, true
			cb.writePending = true
			f.again()
			cb.writePending = false
			f.tickClipboard()
			if f.cb.text != "[ja>en] I love 寿司" || !strings.Contains(f.tray.status, "translated again") {
				t.Fatalf("clipboard=%q status=%q", f.cb.text, f.tray.status)
			}
		})
	}
}

// controlClipboard is the GTK fallback: it needs the focused control window.
type controlClipboard struct {
	*asyncDesktopClipboard
	presented int
}

func (c *controlClipboard) PresentControl() { c.presented++ }

func TestRetranslatePresentsTheControlWindow(t *testing.T) {
	f := newAgainApp(t, jaEn())
	f.press("I love 寿司")
	cb := &controlClipboard{asyncDesktopClipboard: &asyncDesktopClipboard{testClipboard: f.cb, state: platform.DesktopStatus{Wayland: true, ManualClipboard: true}}}
	f.app.cb = cb
	f.again()
	if cb.presented != 1 || f.cb.text != "[en>ja] I love 寿司" {
		t.Fatalf("presented=%d clipboard=%q", cb.presented, f.cb.text)
	}
}

func TestRetranslateChecksTheCurrentLimit(t *testing.T) {
	const text = "I love 寿司"
	f := newAgainApp(t, jaEn())
	f.press(text)
	holds := f.cb.text
	f.conf.MaxChars = 5
	f.handleCommand(cmdRetranslate)
	want := config.SkipMessage(config.SkipTooLong, len([]rune(text)), 5, "")
	if f.translating || len(f.sent()) != 1 || f.cb.text != holds || f.tray.lastNote() != want {
		t.Fatalf("translating=%v requests=%d clipboard=%q note=%q", f.translating, len(f.sent()), f.cb.text, f.tray.lastNote())
	}
	f.wantItem("Translate again as English → Japanese", true) // the limit can be raised again
}

func TestRetranslateKeepsTextInMemoryOnly(t *testing.T) {
	const text = "I love SECRETWORD 寿司"
	var logged bytes.Buffer
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	f := newAgainApp(t, jaEn())
	f.handleCommand(cmdRetranslate) // ignored, with a reason
	f.press(text)
	f.again()
	f.cb.text = "SECRETCOPY"
	f.again() // kept in history, with diagnostics
	f.setAnswer(func(r againRequest) string { return r.content })
	f.again() // an echo
	f.saveConfig(map[string]any{"max_chars": f.conf.MaxChars})
	if err := filepath.WalkDir(f.dir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == "runtime" { // copies of this test binary, which contain the constants
				return filepath.SkipDir
			}
			return nil
		}
		b, err := os.ReadFile(path)
		if bytes.Contains(b, []byte("SECRET")) || bytes.Contains(b, []byte("寿司")) {
			t.Errorf("%s contains the text", path)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	log.SetOutput(io.Discard)
	if s := logged.String(); !strings.Contains(s, "translate again ignored") || strings.Contains(s, "SECRET") || strings.Contains(s, "寿司") {
		t.Errorf("log = %s", s)
	}
}

// An echo is not in the history, but its text is kept for Translate again, so
// the user must be able to clear it.
func TestClearHistoryAfterAnEcho(t *testing.T) {
	f := newAgainApp(t, jaEn())
	if f.clearOffered() {
		t.Fatal("nothing to clear yet")
	}
	f.setAnswer(func(r againRequest) string { return r.content })
	f.press("I love 寿司")
	if len(f.hist.Items()) != 0 || !f.clearOffered() {
		t.Fatalf("history=%d, Clear history offered=%v", len(f.hist.Items()), f.clearOffered())
	}
	f.handleCommand(cmdHistoryClear)
	if f.lastJob != nil || f.clearOffered() {
		t.Fatal("Clear history must drop the last job")
	}
}

func TestRetranslateCommandIDIsUnique(t *testing.T) {
	for _, id := range []int{cmdCheckUpdate, cmdDoUpdate, cmdOpenConfig, cmdPlamoLicense, cmdCancel, cmdHistoryClear, cmdSettings,
		cmdUnloadModel, cmdQuickstart, cmdTranslateClipboard, cmdTranslateAPIToggle, cmdCopyConnectionInfo, cmdRegenerateToken,
		cmdRetryDesktop, cmdChooseShortcuts, cmdModelBase, cmdHistoryBase, cmdHistorySourceBase, cmdHistoryBilingualBase} {
		if id == cmdRetranslate {
			t.Errorf("command id %d is used twice", id)
		}
	}
	if cmdRetranslate >= cmdModelBase {
		t.Error("the id is inside the model range")
	}
}
