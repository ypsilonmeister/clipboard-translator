package app

import (
	"log"
	"time"

	"github.com/ypsilonmeister/clipboard-translator/internal/config"
	"github.com/ypsilonmeister/clipboard-translator/internal/languages"
	"github.com/ypsilonmeister/clipboard-translator/internal/platform"
)

// "Translate again" (Issue #205) translates the last text in the opposite
// direction, for when the direction of mixed-script text was guessed wrongly.
// It repairs the clipboard only: it never pastes and never sends an undo.

// lastJob is the last thing the app did to the clipboard. Like the history it
// is kept in memory only and never logged. It belongs to the UI thread.
type lastJob struct {
	// ineligible is why the job cannot be repeated the other way; then none of
	// the user's text is kept here.
	ineligible string
	targetOnly bool

	source    string // as captured: newline cleanup depends on the direction
	direction languages.Direction
	profile   config.Profile

	// clipboardHolds is what the app left on the clipboard. clipboardKnown is
	// separate because an empty string would match an empty clipboard.
	clipboardHolds string
	clipboardKnown bool
	pasted         bool // a result was auto-pasted, and may still be in the document
}

func (j *lastJob) holdsText() bool { return j != nil && j.ineligible == "" }

// retranslation is what a "Translate again" job knows about the job it repeats.
type retranslation struct {
	expect        string // the clipboard text it may replace
	expectKnown   bool   // false: the clipboard must not be touched
	earlierPasted bool
}

func directionLabel(d languages.Direction) string {
	return languages.Name(d.Source) + " → " + languages.Name(d.Target)
}

// rememberJob records a finished job for "Translate again". holds is what the
// clipboard contains now, if known.
func (a *app) rememberJob(res result, holds string, known bool) {
	switch _, pair := res.direction.Reversed(); {
	case res.action == config.ActionTidy:
		a.lastJob = &lastJob{ineligible: "the last job was a tidy"}
	case res.action == config.ActionTelephone:
		a.lastJob = &lastJob{ineligible: "the last job was a telephone game"}
	case !pair:
		a.lastJob = &lastJob{ineligible: "the last job had only a target language", targetOnly: true}
	default:
		a.lastJob = &lastJob{source: res.original, direction: res.direction, profile: res.profile,
			clipboardHolds: holds, clipboardKnown: known,
			// The app cannot see whether the user has undone the paste since.
			pasted: res.retranslation != nil && res.retranslation.earlierPasted}
	}
}

// retranslateState is the menu label of "Translate again", whether it can run
// now, and if not, why (for the log; it contains none of the user's text).
func (a *app) retranslateState() (label string, enabled bool, why string) {
	const other = "Translate again the other way"
	j := a.lastJob
	switch {
	case j == nil:
		return other, false, "there is no last translation"
	case j.targetOnly:
		return other + " (pair hotkeys only)", false, j.ineligible
	case j.ineligible != "":
		return other, false, j.ineligible
	}
	reversed, _ := j.direction.Reversed()
	label = "Translate again as " + directionLabel(reversed)
	if a.busy() || a.capturing != nil {
		return label, false, "another job is running"
	}
	return label, true, ""
}

// retranslateLast translates the last text again in the opposite direction. The
// text is the stored one: the selection may be gone, and the clipboard holds
// the wrong translation by now.
func (a *app) retranslateLast() {
	// Asked again here: the click may have waited behind a newer job, which it
	// must not cancel.
	if _, ok, why := a.retranslateState(); !ok {
		log.Printf("translate again ignored: %s", why)
		return
	}
	last := *a.lastJob
	direction, _ := last.direction.Reversed()
	a.abortTranslation()
	a.jobOrigin = platform.OriginOther // a menu click, not a hotkey press
	a.trayStateResetAt = time.Time{}
	a.setTrayState(platform.TrayBusy)
	a.resetIdleTimer()
	a.presentManualControl()
	// max_chars may have been lowered since. The direction Check guesses is the
	// one being corrected, so it is ignored.
	if reason, _ := last.profile.Check(last.source, a.conf.MaxChars); reason != config.SkipNone {
		a.reportSkip(last.profile, last.source, reason, a.jobOrigin)
		return
	}
	// Not a fresh selection, so it is never auto-pasted: a paste now would land
	// next to the wrong translation, not over it.
	a.startJob(translationJob{profile: last.profile, source: last.source, direction: direction,
		fromSelection: false, fallback: platform.FallbackNone, capturedAt: a.timeNow(), origin: a.jobOrigin,
		retranslation: &retranslation{expect: last.clipboardHolds, expectKnown: last.clipboardKnown, earlierPasted: last.pasted}})
}

// finishRetranslation reports a "Translate again" result that is now on the
// clipboard. There is deliberately no paste here.
func (a *app) finishRetranslation(res result) {
	label := directionLabel(res.direction)
	log.Print("translated again; ready in clipboard (", platform.PasteShortcut(), " to paste)")
	a.setTrayStateWithTimeout(platform.TrayDone, trayDoneDuration)
	a.tray.SetStatus("Clipboard Translator - translated again (" + label + "); ready (" + platform.PasteShortcut() + ")")
	o := platform.NoticeOptions{Origin: res.origin, ID: platform.NoticeIDCompletion}
	if res.retranslation.earlierPasted {
		// Whatever notify_on_complete says: the document still has the wrong text.
		a.notify("Clipboard Translator", "Translated again ("+label+") and copied. The earlier translation was already pasted: undo it in that app ("+
			platform.UndoShortcut()+"), then paste ("+platform.PasteShortcut()+").", false, o)
		return
	}
	if a.conf.NotifyOnComplete {
		title, msg := platform.CompletionNotification()
		a.notify(title, msg, false, o)
	}
}

const leftoverTooltip = "Clipboard Translator - much of the text was left untranslated; try Translate again in the menu"

// finishLeftover guides the user toward "Translate again as …" when a
// language-pair translation left much of the text untranslated (Issue #205 C).
// The result is already on the clipboard (or pasted); it never retranslates.
func (a *app) finishLeftover(res result, pasted bool) {
	reversed, _ := res.direction.Reversed()
	outcome := "The result is on the clipboard."
	if pasted {
		outcome = "The result was pasted."
	}
	msg := "Much of the text was left untranslated (" + directionLabel(res.direction) + "). " + outcome +
		" To translate the other way, choose \"Translate again as " + directionLabel(reversed) + "\" in the tray menu."
	a.setTrayStateWithTimeout(platform.TrayProblem, trayProblemDuration)
	a.tray.SetStatus(leftoverTooltip)
	a.notify("Check the translation direction", msg, false, platform.NoticeOptions{
		Origin: res.origin,
		ID:     platform.NoticeIDCompletion,
	})
}
