//go:build unix

package deskweb

import (
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cameronsjo/forgectl/internal/desk/ask"
)

func (f *fixture) signOut(csrf string) (code int, location string) {
	f.t.Helper()
	rec := f.do("POST", "/sign-out", url.Values{"csrf": {csrf}}, map[string]string{"Sec-Fetch-Site": "same-origin"}, true)
	return rec.Code, rec.Header().Get("Location")
}

func (f *fixture) signOutsPath() string { return filepath.Join(f.dir, ask.SubDir, signOutsName) }

// TestSignOut_RevokesTheCookieItself replays the cookie after sign-out, as
// another server on the host that received it could.
func TestSignOut_RevokesTheCookieItself(t *testing.T) {
	f := newFixture(t)
	f.login()
	stolen := f.cookie
	f.cookie = nil
	f.login()
	other := f.cookie
	f.cookie = stolen
	if body := f.do("GET", "/", nil, nil, true).Body.String(); !strings.Contains(body, `action="/sign-out"`) {
		t.Fatal("the page has no sign-out button")
	}

	if code, _ := f.signOut("wrong"); code != http.StatusForbidden {
		t.Fatalf("sign-out with a wrong form token: status %d, want 403", code)
	}
	if rec := f.do("GET", "/", nil, nil, true); rec.Code != http.StatusOK {
		t.Fatalf("a refused sign-out ended the session: %d", rec.Code)
	}
	if code, loc := f.signOut(f.csrf()); code != http.StatusSeeOther || loc != "/" {
		t.Fatalf("sign-out: status %d to %q", code, loc)
	}

	form := url.Values{"csrf": {f.csrf()}, "ask": {f.askID}, "kind": {"done"}}
	replay := func(when string) {
		t.Helper()
		for _, path := range []string{"/", "/api/version"} {
			if rec := f.do("GET", path, nil, nil, true); rec.Code != http.StatusUnauthorized {
				t.Errorf("%s: a signed-out cookie read %s: %d", when, path, rec.Code)
			}
		}
		if rec := f.do("POST", "/respond", form, nil, true); rec.Code != http.StatusUnauthorized {
			t.Errorf("%s: a signed-out cookie answered an ask: %d", when, rec.Code)
		}
	}
	replay("after sign-out")

	// Another browser keeps its session.
	f.cookie = other
	if rec := f.do("GET", "/", nil, nil, true); rec.Code != http.StatusOK {
		t.Errorf("signing one browser out ended another's session: %d", rec.Code)
	}

	// A restart, and a later sign-out near the first one's expiry, keep it.
	srv, err := New(f.srv.opts)
	if err != nil {
		t.Fatal(err)
	}
	f.srv, f.h = srv, srv.Handler()
	f.now = f.now.Add(sessionTTL - time.Minute)
	if code, _ := f.signOut(f.csrf()); code != http.StatusSeeOther {
		t.Fatalf("second sign-out: %d", code)
	}
	f.cookie = stolen
	replay("after a restart")

	b, err := os.ReadFile(f.signOutsPath())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), stolen.Value) {
		t.Error("the sign-out list holds a cookie")
	}
	if fi, err := os.Stat(f.signOutsPath()); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("sign-out list mode: %v, %v", fi.Mode(), err)
	}
}

func TestSignOut_ClearsTheCookie(t *testing.T) {
	f := newFixture(t)
	f.login()
	rec := f.do("POST", "/sign-out", url.Values{"csrf": {f.csrf()}}, nil, true)
	cs := rec.Result().Cookies()
	if len(cs) != 1 || cs[0].Name != f.srv.cookieName() || cs[0].Value != "" || cs[0].MaxAge >= 0 {
		t.Fatalf("cookies = %+v, want the session cookie cleared", cs)
	}
}

func TestSignOut_DropsExpiredEntries(t *testing.T) {
	o := signOuts{path: filepath.Join(t.TempDir(), signOutsName)}
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	if err := o.add("old", now); err != nil {
		t.Fatal(err)
	}
	if err := o.add("new", now.Add(sessionTTL+time.Second)); err != nil {
		t.Fatal(err)
	}
	list, err := o.read()
	if err != nil || len(list) != 1 {
		t.Fatalf("list = %v, %v; want only the new entry", list, err)
	}
	if ok, _ := o.has("new"); !ok {
		t.Error("the new entry is missing")
	}
}

// A list that cannot be read refuses every session, and a sign-out that
// cannot be recorded says so and leaves the cookie in place.
func TestSignOut_UnreadableListFailsClosed(t *testing.T) {
	f := newFixture(t)
	f.login()
	if err := os.WriteFile(f.signOutsPath(), []byte("garbage\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if rec := f.do("GET", "/", nil, nil, true); rec.Code != http.StatusUnauthorized {
		t.Errorf("a damaged sign-out list let a session in: %d", rec.Code)
	}
	if err := os.Remove(f.signOutsPath()); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(t.TempDir(), "elsewhere"), f.signOutsPath()); err != nil {
		t.Fatal(err)
	}
	if rec := f.do("GET", "/", nil, nil, true); rec.Code != http.StatusUnauthorized {
		t.Errorf("a symlinked sign-out list let a session in: %d", rec.Code)
	}
}

func TestRender_SelfLabelledLookalikeHosts(t *testing.T) {
	const cyr = "https://\u0456thub.com/x" // Cyrillic і
	host := ask.DisplayHost(cyr)
	if !strings.HasPrefix(host, "xn--") {
		t.Fatalf("DisplayHost(%q) = %q", cyr, host)
	}
	for name, md := range map[string]string{
		"bare address":         "Open <" + cyr + "> now",
		"label is the URL":     "Open [" + cyr + "](" + cyr + ") now",
		"punycode in its path": "Open <https://\u0456thub.com/" + host + "/x> now",
	} {
		if got := string(renderSteps(md)); !strings.Contains(got, "("+host+")") {
			t.Errorf("%s: steps show no punycode host: %s", name, got)
		}
	}
	for _, md := range []string{"See https://github.com/x", "<https://GitHub.com/x>", "[https://github.com/x](https://github.com/x)", "mail <a@example.com>"} {
		if got := string(renderSteps(md)); strings.Contains(got, "(") {
			t.Errorf("%q: a plain host is repeated: %s", md, got)
		}
	}
	it := ask.Item{Ask: ask.Ask{Links: []ask.Link{{URL: cyr}, {Label: cyr, URL: cyr}, {URL: "https://github.com/x"}}}}
	got := view(it, time.Now(), time.UTC).Links
	if len(got) != 3 || got[0].Host != host || got[1].Host != host || got[2].Host != "" {
		t.Errorf("ask links = %+v, want the punycode host on the first two only", got)
	}
}
