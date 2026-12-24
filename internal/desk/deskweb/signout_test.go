//go:build unix

package deskweb

import (
	"io"
	"net/http"
	"net/http/httptest"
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
	f := newFixture(t)
	session := func() string {
		v, err := f.srv.keys.newSession(f.now)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	old := session()
	// Issued while the clock was a month ahead, so it expires a month late.
	start := f.now
	f.now = start.Add(30 * 24 * time.Hour)
	ahead := session()
	f.now = start
	for _, v := range []string{old, ahead} {
		if err := f.srv.outs.add(v, f.now); err != nil {
			t.Fatal(err)
		}
	}
	f.now = start.Add(sessionTTL + time.Minute)
	if err := f.srv.outs.add(session(), f.now); err != nil {
		t.Fatal(err)
	}
	if list, err := f.srv.outs.read(); err != nil || len(list) != 2 {
		t.Fatalf("list = %v, %v; want the expired entry dropped and the other two kept", list, err)
	}
	if ok, _ := f.srv.outs.has(ahead); !ok {
		t.Error("an entry was dropped before its cookie expires")
	}
}

// A request whose body arrives after the sign-out is refused.
func TestSignOut_EndsARequestInFlight(t *testing.T) {
	f := newFixture(t)
	f.login()
	form := url.Values{"csrf": {f.csrf()}, "ask": {f.askID}, "kind": {"done"}}.Encode()
	body := &signOutMidBody{Reader: strings.NewReader(form), do: func() { f.signOut(f.csrf()) }}
	req := httptest.NewRequestWithContext(t.Context(), "POST", "/respond", body)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Host = testHost
	req.AddCookie(f.cookie)
	rec := httptest.NewRecorder()
	f.h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("a request held open across the sign-out: status %d, want 401", rec.Code)
	}
}

type signOutMidBody struct {
	io.Reader
	do func()
}

func (b *signOutMidBody) Read(p []byte) (int, error) {
	if b.do != nil {
		b.do()
		b.do = nil
	}
	return b.Reader.Read(p)
}

// A list that cannot be read refuses every session, and a sign-out that
// cannot be recorded says so and leaves the cookie in place.
func TestSignOut_UnreadableListFailsClosed(t *testing.T) {
	f := newFixture(t)
	f.login()
	for _, content := range []string{"garbage\n", ""} {
		if err := os.WriteFile(f.signOutsPath(), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if rec := f.do("GET", "/", nil, nil, true); rec.Code != http.StatusUnauthorized {
			t.Errorf("a damaged sign-out list (%q) let a session in: %d", content, rec.Code)
		}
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
	for md, want := range map[string]string{
		"<https://\u017facebook.com/x>":     "(sacebook.com)",
		"<https://a_b.g\u0456thub.com/x>":   "(unsafe address)",
		"<https://github.com:@evil.test/x>": "(unsafe address)",
	} {
		if got := string(renderSteps(md)); !strings.Contains(got, want) {
			t.Errorf("%q: want %s: %s", md, want, got)
		}
	}
	it := ask.Item{Ask: ask.Ask{Links: []ask.Link{{URL: cyr}, {Label: cyr, URL: cyr}, {URL: "https://github.com/x"}}}}
	got := view(it, time.Now(), time.UTC).Links
	if len(got) != 3 || got[0].Host != host || got[1].Host != host || got[2].Host != "" {
		t.Errorf("ask links = %+v, want the punycode host on the first two only", got)
	}
}
