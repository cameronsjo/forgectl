//go:build unix

// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package tui

import (
	"strings"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"

	"github.com/cameronsjo/forgectl/internal/desk/ask"
)

// Answering an ask from the dashboard: d, r, l and s on a selected ask open a
// prompt in the footer, and the prompt's answer is recorded in the asks log.
// y is a script's key only and never does anything to an ask.

// deskAskPrompt is an open answer prompt. It holds the ask it opened on: the
// answer goes there, not to whatever row a rescan has put under the cursor.
type deskAskPrompt struct {
	kind  ask.Kind
	item  ask.Item
	input textinput.Model // reply and link
	err   string
}

// typing reports whether the prompt takes text.
func (p *deskAskPrompt) typing() bool { return p.kind == ask.KindReply || p.kind == ask.KindLink }

// deskAskDoneMsg is a recorded, or refused, answer.
type deskAskDoneMsg struct {
	item      ask.Item
	resp      ask.Response
	notifyErr error
	err       error
}

// askKey handles key with the ask it selected, and reports whether it was an
// ask's key; the others mean what they do on a script.
func (m deskModel) askKey(it ask.Item, key string) (deskModel, tea.Cmd, bool) {
	kind, ok := deskAskKinds[key]
	if !ok {
		return m, nil, false
	}
	switch {
	case m.askLog == nil:
		m.message = m.styles().Warn.Render("not answered: the asks log could not be opened")
		return m, nil, true
	case m.askBusy != "":
		m.message = m.styles().Warn.Render("still recording the last answer")
		return m, nil, true
	case !it.Ask.Allows(kind):
		m.message = m.styles().Warn.Render("this ask does not take " + string(kind))
		return m, nil, true
	case m.moved != (watched{}):
		// As y and s do on a script (#1098): a scan, not a key, put this ask
		// here, and an answer has no undo.
		m.message = m.styles().Warn.Render(safeMessage("not answered: the selection moved from " + itemLabel(m.moved.name) + " to this ask · check it, then " + key))
		m.moved = watched{}
		return m, nil, true
	}
	p := &deskAskPrompt{kind: kind, item: it}
	m.askPrompt = p
	if !p.typing() {
		return m, nil, true
	}
	p.input = textinput.New()
	p.input.Prompt = "reply> "
	p.input.CharLimit = ask.MaxReply
	if kind == ask.KindLink {
		p.input.Prompt = "link> "
		p.input.Placeholder = "https://…"
		p.input.CharLimit = ask.MaxURL
	}
	m.sizeAskInput()
	return m, p.input.Focus(), true
}

// closeAskPrompt closes the prompt. In a short window it covered the
// dashboard, and a second line typed after enter arrives as keys. With askAt
// set, the next key restarts the landing window, as when a pager closes.
func (m *deskModel) closeAskPrompt() {
	m.askPrompt = nil
	m.askAt = m.now()
}

// sizeAskInput fits an open text prompt to the window.
func (m deskModel) sizeAskInput() {
	if m.askPrompt != nil && m.askPrompt.typing() {
		m.askPrompt.input.SetWidth(max(m.screenWidth()-12, 20))
	}
}

// askPromptKey handles a key while an answer prompt is open.
func (m deskModel) askPromptKey(k tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	p, key := m.askPrompt, k.String()
	if p.typing() {
		return m.askInputKey(k)
	}
	if key == "y" || (p.kind == ask.KindDone && key == "d") {
		// y never acts on an ask. A held d opens the prompt and goes no
		// further: the next ask takes this one's place once it is answered,
		// so a d that also confirmed would run down the list.
		return m, nil
	}
	m.closeAskPrompt()
	switch p.kind {
	case ask.KindDone:
		if key == "enter" {
			return m.respond(p.item, ask.Response{Kind: ask.KindDone})
		}
	case ask.KindSnooze:
		if until, ok := snoozeChoice(key, m.now()); ok {
			return m.respond(p.item, ask.Response{Kind: ask.KindSnooze, Until: &until})
		}
	}
	m.message = m.styles().Muted.Render("cancelled")
	return m, nil
}

// askInputKey handles a key while a reply or a link is being typed.
func (m deskModel) askInputKey(k tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	p := m.askPrompt
	switch k.String() {
	case "esc":
		m.closeAskPrompt()
		m.message = m.styles().Muted.Render("cancelled")
		return m, nil
	case "enter":
		v := strings.TrimSpace(p.input.Value())
		if v == "" {
			p.err = "empty; type something or esc to cancel"
			return m, nil
		}
		r := ask.Response{Kind: ask.KindReply, Text: v}
		if p.kind == ask.KindLink {
			if !ask.SafeURL(v) {
				p.err = "only http and https links with a host are accepted"
				return m, nil
			}
			r = ask.Response{Kind: ask.KindLink, URL: v}
		}
		m.closeAskPrompt()
		return m.respond(p.item, r)
	}
	var cmd tea.Cmd
	p.input, cmd = p.input.Update(k)
	p.err = ""
	return m, cmd
}

// askPagerLines is the whole ask for the v pager, inert.
func askPagerLines(it ask.Item) []string {
	a := it.Ask
	meta := a.ID + " · " + a.Bucket.Label()
	if a.From != "" {
		meta += " · from " + a.From
	}
	if a.Notify != "" {
		meta += " · notifies " + a.Notify
	}
	raw := append([]string{a.Title, meta, ""}, askBody(a)...)
	for _, n := range it.Notified {
		if !n.OK {
			raw = append(raw, "notify to "+n.Address+" failed: "+n.Error)
		}
	}
	return pagerLines(strings.Join(raw, "\n"), false)
}

// respond records r against it, off the update loop: the notify runs hc,
// which can take seconds. The answered ask leaves the queue, and where the
// cursor lands is guarded like the move after a skip (landFrom).
func (m deskModel) respond(it ask.Item, r ask.Response) (tea.Model, tea.Cmd) {
	r.Ask, r.Via = it.Ask.ID, "ui"
	m.askBusy = it.Ask.ID
	if sel, ok := m.selected(); ok && sel.ask != nil && sel.ask.Ask.ID == it.Ask.ID {
		m.landFrom = it.Ask.ID
		m.resolve(watchOf(sel))
	}
	m.message = m.styles().Muted.Render("recording…")
	store, ctx := m.askLog.store, m.ctx
	return m, func() tea.Msg {
		item, saved, notifyErr, err := store.Respond(ctx, r)
		if err == nil && item.Ask.ID == "" {
			item = it
		}
		return deskAskDoneMsg{item: item, resp: saved, notifyErr: notifyErr, err: err}
	}
}

// askDone reports a recorded or refused answer and rescans.
func (m deskModel) askDone(t deskAskDoneMsg) (tea.Model, tea.Cmd) {
	id := m.askBusy
	m.askBusy = ""
	if t.err != nil {
		if m.landFrom == id {
			// Not answered: the cursor is still on an ask the operator is
			// reading, so a scan that takes it away is a move under them.
			m.landFrom = ""
			m.watchSelection()
		}
		m.message = m.styles().Danger.Render(safeMessage("not recorded: " + t.err.Error()))
		return m, m.rescan()
	}
	text, warn := respondedStatus(t.item, t.resp, t.notifyErr)
	st := m.styles().OK
	if warn {
		st = m.styles().Warn
	}
	m.message = st.Render(safeMessage(text))
	return m, m.rescan()
}

// askFooter is the open prompt. Each names the ask it answers.
func (m deskModel) askFooter() string {
	st, p, width := m.styles(), m.askPrompt, m.screenWidth()
	title := "“" + cut(deskText(p.item.Ask.Title), max(width/2-8, 12)) + "”"
	switch p.kind {
	case ask.KindDone:
		return strings.Join(promptLines(st.Warn, " mark "+title+" done?", []string{"enter confirms", "esc cancels"}, width), "\n")
	case ask.KindSnooze:
		return strings.Join(promptLines(st.Warn, " snooze "+title+" for:", []string{"1 one hour", "2 four hours", "3 until 9:00 tomorrow", "4 one week", "esc cancels"}, width), "\n")
	}
	head := st.Muted.Render(" enter sends · esc cancels · to " + title)
	if p.err != "" {
		head = " " + st.Danger.Render(p.err)
	}
	return head + "\n " + p.input.View()
}
