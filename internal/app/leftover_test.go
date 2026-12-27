package app

import (
	"bytes"
	"errors"
	"io"
	"log"
	"os"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/ypsilonmeister/clipboard-translator/internal/config"
	"github.com/ypsilonmeister/clipboard-translator/internal/languages"
	"github.com/ypsilonmeister/clipboard-translator/internal/platform"
	"github.com/ypsilonmeister/clipboard-translator/internal/settings"
)

const (
	leftoverSrc = "npm run build и потом npm run test"
	leftoverOut = "npm run build, а затем npm run test"
)

func TestLeftoverTooltipFitsWindowsLimit(t *testing.T) {
	if n := len(utf16.Encode([]rune(leftoverTooltip))); n > 127 {
		t.Fatalf("leftoverTooltip is %d UTF-16 code units, exceeds Windows szTip limit 127", n)
	}
}

func TestLeftoverCoreAndA2Recovery(t *testing.T) {
	wantTitle := "Check the translation direction"
	wantBody := `Much of the text was left untranslated (English → Russian). The result is on the clipboard. To translate the other way, choose "Translate again as Russian → English" in the tray menu.`

	for _, notifyOnComplete := range []bool{false, true} {
		name := "notify_off"
		if notifyOnComplete {
			name = "notify_on"
		}
		t.Run(name, func(t *testing.T) {
			f := newAgainApp(t, config.Profile{Languages: []string{"en", "ru"}})
			f.conf.NotifyOnComplete = notifyOnComplete
			now := time.Now()
			f.now = func() time.Time { return now }
			f.setAnswer(func(r againRequest) string {
				if r.source == "en" {
					return leftoverOut
				}
				return "npm run build and then npm run test"
			})

			f.press(leftoverSrc)

			if f.cb.text != leftoverOut {
				t.Fatalf("clipboard = %q, want %q", f.cb.text, leftoverOut)
			}
			if items := f.hist.Items(); len(items) != 1 || items[0].Translated != leftoverOut {
				t.Fatalf("history = %+v", items)
			}
			if !f.lastJob.holdsText() || f.lastJob.source != leftoverSrc || f.lastJob.pasted {
				t.Fatalf("lastJob = %+v", f.lastJob)
			}
			if f.tray.lastState() != platform.TrayProblem {
				t.Fatalf("tray state = %v, want %v", f.tray.lastState(), platform.TrayProblem)
			}
			if f.tray.status != leftoverTooltip {
				t.Fatalf("status = %q, want %q", f.tray.status, leftoverTooltip)
			}
			if len(f.tray.notes) != 1 || f.tray.lastTitle() != wantTitle || f.tray.lastNote() != wantBody || f.tray.lastError() {
				t.Fatalf("notes=%q titles=%q errs=%v", f.tray.notes, f.tray.titles, f.tray.errs)
			}
			wantOpts := platform.NoticeOptions{Origin: platform.OriginHotkey, ID: platform.NoticeIDCompletion}
			if f.tray.lastOpts() != wantOpts {
				t.Fatalf("opts = %+v, want %+v", f.tray.lastOpts(), wantOpts)
			}

			// TrayProblem resets to TrayIdle after trayProblemDuration.
			now = now.Add(trayProblemDuration + 100*time.Millisecond)
			f.tickTransientStatus()
			if f.tray.lastState() != platform.TrayIdle {
				t.Fatalf("tray state after timeout = %v, want %v", f.tray.lastState(), platform.TrayIdle)
			}

			// A2 retranslates in the opposite direction and never triggers another leftover notice.
			notesBefore := len(f.tray.notes)
			f.again()
			if f.cb.text != "npm run build and then npm run test" {
				t.Fatalf("after A2 clipboard = %q", f.cb.text)
			}
			for _, title := range f.tray.titles[notesBefore:] {
				if title == wantTitle {
					t.Fatal("A2 retranslation must not trigger a leftover notice")
				}
			}
		})
	}
}

func TestLeftoverOverlaps(t *testing.T) {
	t.Run("pasteNow succeeded", func(t *testing.T) {
		f := newAgainApp(t, config.Profile{Languages: []string{"en", "ru"}})
		f.conf.AutoPaste = true
		f.setAnswer(func(r againRequest) string {
			if r.source == "en" {
				return leftoverOut
			}
			return "npm run build and then npm run test"
		})
		f.press(leftoverSrc)
		if *f.pastes != 1 || !f.lastJob.pasted {
			t.Fatalf("pastes=%d pasted=%v", *f.pastes, f.lastJob.pasted)
		}
		if f.tray.status != leftoverTooltip {
			t.Fatalf("status = %q, want %q", f.tray.status, leftoverTooltip)
		}
		for _, s := range f.tray.statuses {
			if strings.Contains(s, "translation pasted") {
				t.Fatalf("unexpected redundant pasted status in %q", f.tray.statuses)
			}
		}
		if f.tray.lastState() != platform.TrayProblem {
			t.Fatalf("state = %v, want %v", f.tray.lastState(), platform.TrayProblem)
		}
		wantBody := `Much of the text was left untranslated (English → Russian). The result was pasted. To translate the other way, choose "Translate again as Russian → English" in the tray menu.`
		if len(f.tray.notes) != 1 || f.tray.lastNote() != wantBody || strings.Contains(f.tray.lastNote(), "Ctrl+Z") || strings.Contains(f.tray.lastNote(), "Cmd+Z") {
			t.Fatalf("notes = %q, want %q", f.tray.notes, wantBody)
		}
		// A2 still advises undo + paste after auto-paste.
		f.again()
		if !strings.Contains(f.tray.lastNote(), "undo it in that app ("+platform.UndoShortcut()+")") {
			t.Fatalf("A2 note = %q", f.tray.lastNote())
		}
	})

	t.Run("pasteNow failed", func(t *testing.T) {
		a, tray, cb, _, _ := uxApp(t)
		a.conf.AutoPaste = true
		a.paste = func(uintptr) error { return errors.New("keys held") }
		cb.text = leftoverSrc
		g := pending(a)
		a.handleResult(result{
			original:      leftoverSrc,
			translated:    leftoverOut,
			generation:    g,
			direction:     languages.Direction{Source: "en", Target: "ru"},
			window:        100,
			fromSelection: true,
			origin:        platform.OriginHotkey,
		})
		if len(tray.notes) != 1 || !strings.Contains(tray.lastNote(), "could not be pasted") {
			t.Fatalf("notes = %q", tray.notes)
		}
		if tray.status != leftoverTooltip {
			t.Fatalf("status = %q, want %q", tray.status, leftoverTooltip)
		}
		if tray.lastState() != platform.TrayDone {
			t.Fatalf("state = %v, want %v", tray.lastState(), platform.TrayDone)
		}
	})

	t.Run("pasteWindowChanged", func(t *testing.T) {
		a, tray, cb, _, fg := uxApp(t)
		a.conf.AutoPaste = true
		*fg = 200
		cb.text = leftoverSrc
		g := pending(a)
		a.handleResult(result{
			original:      leftoverSrc,
			translated:    leftoverOut,
			generation:    g,
			direction:     languages.Direction{Source: "en", Target: "ru"},
			window:        100,
			fromSelection: true,
			origin:        platform.OriginHotkey,
		})
		if len(tray.notes) != 1 || !strings.Contains(tray.lastNote(), "active window changed") {
			t.Fatalf("notes = %q", tray.notes)
		}
		if tray.status != leftoverTooltip {
			t.Fatalf("status = %q, want %q", tray.status, leftoverTooltip)
		}
		if tray.lastState() != platform.TrayDone {
			t.Fatalf("state = %v, want %v", tray.lastState(), platform.TrayDone)
		}
	})

	t.Run("FallbackNoCopy does not consume noCopyNotified", func(t *testing.T) {
		a, tray, cb, _, _ := uxApp(t)
		cb.text = leftoverSrc
		g := pending(a)
		a.handleResult(result{
			original:   leftoverSrc,
			translated: leftoverOut,
			generation: g,
			direction:  languages.Direction{Source: "en", Target: "ru"},
			fallback:   platform.FallbackNoCopy,
			origin:     platform.OriginHotkey,
		})
		if len(tray.notes) != 1 || tray.lastTitle() != "Check the translation direction" {
			t.Fatalf("titles=%q notes=%q", tray.titles, tray.notes)
		}
		if a.noCopyNotified {
			t.Fatal("leftover notice must not consume noCopyNotified")
		}
		if tray.status != leftoverTooltip || tray.lastState() != platform.TrayProblem {
			t.Fatalf("status=%q state=%v", tray.status, tray.lastState())
		}
		// A later normal FallbackNoCopy translation still gets the one-time notice.
		cb.text = "Hello"
		g = pending(a)
		a.handleResult(result{
			original:   "Hello",
			translated: "こんにちは",
			generation: g,
			direction:  languages.Direction{Source: "en", Target: "ja"},
			fallback:   platform.FallbackNoCopy,
			origin:     platform.OriginHotkey,
		})
		if !a.noCopyNotified || len(tray.notes) != 2 || !strings.Contains(tray.lastNote(), "No selection was copied") {
			t.Fatalf("noCopyNotified=%v notes=%q", a.noCopyNotified, tray.notes)
		}
	})
}

func TestLeftoverBilingualUsesRawTranslation(t *testing.T) {
	t.Run("fires on raw leftover", func(t *testing.T) {
		a, tray, cb, _, _ := uxApp(t)
		cb.text = leftoverSrc
		g := pending(a)
		a.handleResult(result{
			original:   leftoverSrc,
			translated: leftoverOut,
			generation: g,
			direction:  languages.Direction{Source: "en", Target: "ru"},
			output:     config.OutputBilingual,
		})
		if cb.text != leftoverSrc+"\n"+leftoverOut {
			t.Fatalf("clipboard = %q", cb.text)
		}
		if len(tray.notes) != 1 || tray.lastTitle() != "Check the translation direction" {
			t.Fatalf("titles=%q notes=%q", tray.titles, tray.notes)
		}
	})
	t.Run("does not fire on good bilingual translation", func(t *testing.T) {
		a, tray, cb, _, _ := uxApp(t)
		src := "The word тоска has no exact equivalent in English today."
		out := "У слова тоска сегодня нет точного эквивалента в английском языке."
		cb.text = src
		g := pending(a)
		a.handleResult(result{
			original:   src,
			translated: out,
			generation: g,
			direction:  languages.Direction{Source: "en", Target: "ru"},
			output:     config.OutputBilingual,
		})
		if len(tray.notes) != 0 {
			t.Fatalf("unexpected notice: %q %q", tray.titles, tray.notes)
		}
	})
}

func TestLeftoverExclusions(t *testing.T) {
	checkNoLeftover := func(t *testing.T, tray *fakeTray) {
		t.Helper()
		for _, title := range tray.titles {
			if title == "Check the translation direction" {
				t.Fatalf("unexpected leftover notice: %q %q", tray.titles, tray.notes)
			}
		}
	}

	t.Run("target-only", func(t *testing.T) {
		a, tray, cb, _, _ := uxApp(t)
		cb.text = leftoverSrc
		a.handleResult(result{original: leftoverSrc, translated: leftoverOut, generation: pending(a), direction: languages.Direction{Target: "ru"}})
		checkNoLeftover(t, tray)
	})
	for _, action := range []string{config.ActionTidy, config.ActionTelephone} {
		t.Run(action, func(t *testing.T) {
			a, tray, cb, _, _ := uxApp(t)
			cb.text = leftoverSrc
			a.handleResult(result{original: leftoverSrc, translated: leftoverOut, generation: pending(a), action: action, direction: languages.Direction{Source: "en", Target: "ru"}})
			checkNoLeftover(t, tray)
		})
	}
	t.Run("both non-latin", func(t *testing.T) {
		a, tray, cb, _, _ := uxApp(t)
		src := "npm run build and then npm run test テスト"
		out := "npm run build and then npm run test 테스트"
		cb.text = src
		a.handleResult(result{original: src, translated: out, generation: pending(a), direction: languages.Direction{Source: "ja", Target: "ko"}})
		checkNoLeftover(t, tray)
	})
	t.Run("type R", func(t *testing.T) {
		a, tray, cb, _, _ := uxApp(t)
		cb.text = "I love 寿司"
		a.handleResult(result{original: "I love 寿司", translated: "I love sushi", generation: pending(a), direction: languages.Direction{Source: "ja", Target: "en"}})
		checkNoLeftover(t, tray)
	})
	t.Run("exact echo", func(t *testing.T) {
		a, tray, cb, _, _ := uxApp(t)
		cb.text = leftoverSrc
		a.handleResult(result{original: leftoverSrc, translated: leftoverSrc, generation: pending(a), direction: languages.Direction{Source: "en", Target: "ru"}})
		checkNoLeftover(t, tray)
	})
	t.Run("retranslation result", func(t *testing.T) {
		a, tray, cb, _, _ := uxApp(t)
		cb.text = "prev"
		a.handleResult(result{
			original:      leftoverSrc,
			translated:    leftoverOut,
			generation:    pending(a),
			direction:     languages.Direction{Source: "en", Target: "ru"},
			retranslation: &retranslation{expect: "prev", expectKnown: true},
		})
		checkNoLeftover(t, tray)
	})
	t.Run("translate API", func(t *testing.T) {
		a, tray, _, _, _ := uxApp(t)
		reply := make(chan settings.Reply, 1)
		a.apiReply = reply
		a.handleResult(result{original: leftoverSrc, translated: leftoverOut, generation: pending(a), direction: languages.Direction{Source: "en", Target: "ru"}})
		<-reply
		checkNoLeftover(t, tray)
	})
	t.Run("clipboard write error", func(t *testing.T) {
		a, tray, cb, _, _ := uxApp(t)
		cb.text = leftoverSrc
		cb.err = errors.New("clipboard locked")
		a.handleResult(result{original: leftoverSrc, translated: leftoverOut, generation: pending(a), direction: languages.Direction{Source: "en", Target: "ru"}})
		checkNoLeftover(t, tray)
	})
	t.Run("clipboard changed during translation", func(t *testing.T) {
		a, tray, cb, _, _ := uxApp(t)
		cb.text = "user copied something else"
		a.handleResult(result{original: leftoverSrc, translated: leftoverOut, generation: pending(a), direction: languages.Direction{Source: "en", Target: "ru"}})
		checkNoLeftover(t, tray)
	})
}

func TestLeftoverLogPrivacy(t *testing.T) {
	const src = "secretword run build и потом run test today"
	const out = "secretword run build, а затем run test today"
	var logged bytes.Buffer
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	a, _, cb, _, _ := uxApp(t)
	cb.text = src
	a.handleResult(result{
		original:   src,
		translated: out,
		generation: pending(a),
		direction:  languages.Direction{Source: "en", Target: "ru"},
	})
	log.SetOutput(io.Discard)
	s := logged.String()
	if !strings.Contains(s, "much of the text was left untranslated (en -> ru)") {
		t.Fatalf("expected leftover log line, got %q", s)
	}
	for _, forbidden := range []string{"secretword", "потом", "затем", src, out} {
		if strings.Contains(s, forbidden) {
			t.Fatalf("log leaked %q: %s", forbidden, s)
		}
	}
}
