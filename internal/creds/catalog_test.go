// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package creds

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// Every value in these files is made up, and so is the ciphertext.
const (
	testStore = `app:
    token: ENC[AES256_GCM,data:YWFh,iv:YmJi,tag:Y2Nj,type:str]
    pasted: ENC[AES256_GCM,data:ZGRk,iv:YmJi,tag:Y2Nj,type:str]
    inner:
        master: ENC[AES256_GCM,data:ZWVl,iv:YmJi,tag:Y2Nj,type:str]
        both: ENC[AES256_GCM,data:ZmZm,iv:YmJi,tag:Y2Nj,type:str]
stray: ENC[AES256_GCM,data:Z2dn,iv:YmJi,tag:Y2Nj,type:str]
sops:
    lastmodified: "2026-01-01T00:00:00Z"
    mac: ENC[AES256_GCM,data:bWFj,iv:YmJi,tag:Y2Nj,type:str]
    version: 3.13.3
`
	testCatalog = `version: 1
after: Run the backup.
stores:
  secrets.sops.yaml:
    app.token: {who: self, change: slot, make: hex32}
    app.pasted: {who: you, change: slot, from: "Example, Settings", expires: 2027-01-31}
    app.inner.master: {who: locked, note: Data is unreadable without it.}
    app.inner.both: {who: self}
`
)

func write(t *testing.T, root, name, text string) {
	t.Helper()
	path := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil { //nolint:gosec // G703: a path in the test's own temp dir
		t.Fatal(err)
	}
}

func testRoot(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	write(t, root, CatalogFile, testCatalog)
	write(t, root, "secrets.sops.yaml", testStore)
	return root
}

func load(t *testing.T, root string) *Catalog {
	t.Helper()
	c, err := Load(root)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func find(t *testing.T, c *Catalog, name string) Entry {
	t.Helper()
	e, err := c.Find(name)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func TestLoad(t *testing.T) {
	c := load(t, testRoot(t))
	var names []string
	for _, e := range c.Entries {
		names = append(names, e.Name)
	}
	want := []string{"app.inner.both", "app.inner.master", "app.pasted", "app.token", "stray"}
	if !slices.Equal(names, want) {
		t.Fatalf("names = %v, want %v", names, want)
	}
	if e := find(t, c, "app.pasted"); e.Who != WhoYou || e.From != "Example, Settings" || e.Expires != "2027-01-31" || e.Line != 3 || !e.Slot() {
		t.Errorf("app.pasted = %+v", e)
	}
	if e := find(t, c, "stray"); e.Who != WhoUnsorted {
		t.Errorf("a name without a catalogue line reads %q, want unsorted", e.Who)
	}
	if c.After != "Run the backup." {
		t.Errorf("After = %q", c.After)
	}
}

func TestLoad_Refuses(t *testing.T) {
	if _, err := Load(t.TempDir()); err == nil || !strings.Contains(err.Error(), CatalogFile) {
		t.Errorf("no catalogue: err = %v", err)
	}
	for name, files := range map[string][2]string{
		"a store that isn't SOPS":             {testCatalog, "app:\n    token: x\n"},
		"a store outside the repository":      {"stores:\n  ../secrets.sops.yaml: {}\n", testStore},
		"a catalogue without a stores block":  {"version: 1\n", testStore},
		"a catalogue whose stores is a list":  {"stores: [a]\n", testStore},
		"a catalogue that isn't YAML at all":  {"\t:", testStore},
		"a store that the catalogue lost":     {"stores:\n  other.sops.yaml: {}\n", testStore},
		"a store that is empty":               {testCatalog, ""},
		"a store that holds only a sequence":  {testCatalog, "- a\n"},
		"an absolute path to a store":         {"stores:\n  /etc/passwd: {}\n", testStore},
		"a catalogue that is only a comment":  {"# nothing\n", testStore},
		"a store whose sops block is missing": {testCatalog, "stray: ENC[x]\n"},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			write(t, root, CatalogFile, files[0])
			write(t, root, "secrets.sops.yaml", files[1])
			if _, err := Load(root); err == nil {
				t.Error("no error")
			}
		})
	}
}

// A pasted secret can land in the name's place, so no error may repeat it.
func TestFind_NeverEchoesTheArgument(t *testing.T) {
	c := load(t, testRoot(t))
	for _, arg := range []string{"made-up-secret-value", "app", ""} {
		_, err := c.Find(arg)
		if err == nil {
			t.Fatalf("%q was found", arg)
		}
		if arg == "made-up-secret-value" && strings.Contains(err.Error(), arg) {
			t.Errorf("the error repeats the argument: %v", err)
		}
	}
	if _, err := c.Find("app"); !strings.Contains(err.Error(), "app.token") {
		t.Errorf("no close names in %v", err)
	}
}

// Two slots with one name: taking the first could replace the wrong one.
func TestFind_RefusesASharedName(t *testing.T) {
	twoStores := testRoot(t)
	write(t, twoStores, CatalogFile, testCatalog+"  other.sops.yaml:\n    app.token: {who: self, change: slot, make: hex32}\n")
	write(t, twoStores, "other.sops.yaml", testStore)
	dotted := testRoot(t)
	write(t, dotted, "secrets.sops.yaml", "app.token: ENC[AES256_GCM,data:YWFh,iv:YmJi,tag:Y2Nj,type:str]\n"+testStore)
	for want, root := range map[string]string{"other.sops.yaml line 2": twoStores, "secrets.sops.yaml line 3": dotted} {
		_, err := load(t, root).Find("app.token")
		if err == nil || !strings.Contains(err.Error(), "more than one") || !strings.Contains(err.Error(), want) {
			t.Errorf("err = %v, want %q", err, want)
		}
	}
}

func TestReads_StayInTheRepository(t *testing.T) {
	outside := t.TempDir()
	write(t, outside, "elsewhere", testStore)
	link := func(root, name string) {
		t.Helper()
		_ = os.Remove(filepath.Join(root, name))
		if err := os.Symlink(filepath.Join(outside, "elsewhere"), filepath.Join(root, name)); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"secrets.sops.yaml", CatalogFile} {
		root := testRoot(t)
		link(root, name)
		if _, err := Load(root); err == nil {
			t.Errorf("read %s through a link that leaves the repository", name)
		}
	}
	root := testRoot(t)
	link(root, "a.tmpl")
	if err := load(t, root).AddReaders([]string{"a.tmpl"}); err == nil {
		t.Error("read a template through a link that leaves the repository")
	}
}

func TestCanReplace(t *testing.T) {
	c := load(t, testRoot(t))
	for name, want := range map[string]string{
		"app.token":        "",
		"app.pasted":       "",
		"app.inner.master": "locked",
		"app.inner.both":   "more than one place",
		"stray":            "no line in",
	} {
		err := find(t, c, name).CanReplace()
		if want == "" && err != nil || want != "" && (err == nil || !strings.Contains(err.Error(), want)) {
			t.Errorf("%s: err = %v, want %q", name, err, want)
		}
	}
	held := find(t, c, "app.token")
	held.Hold = "Wait for the log fix."
	if err := held.CanReplace(); err == nil || !strings.Contains(err.Error(), "Wait for the log fix.") {
		t.Errorf("a held entry: err = %v", err)
	}
	odd := find(t, c, "app.token")
	odd.Make = "rsa"
	if err := odd.CanReplace(); err == nil {
		t.Error("a kind of value this version can't make was allowed")
	}
}

func TestAddReaders(t *testing.T) {
	root := testRoot(t)
	write(t, root, "stack/appdata/door/config.yaml.tmpl", "key: {{ $secrets.app.token }}\nother: {{ dig \"app\" \"pasted\" \"\" $secrets }}\n")
	write(t, root, "stack/compose/core.yml.tmpl", `x-common:
  not_a_service:
    a: "{{ $secrets.stray }}"
services:
  web:
    environment:
      A: "{{ $secrets.app.token }}"
      # B: "{{ $secrets.app.pasted }}"
  worker: # in the background
    environment:
      C: "{{ index $secrets "app" "inner" "both" }}"
`)
	write(t, root, "stack/anchor.yml.tmpl", "services:\n  first:\n    a: 1\n  second: &second\n    b: \"{{ $secrets.app.pasted }}\"\n")
	write(t, root, "stack/group.tmpl", "{{ range $k, $v := $secrets.app.inner }}x{{ end }}\n")
	c := load(t, root)
	if err := c.AddReaders([]string{"stack/appdata/door/config.yaml.tmpl", "stack/compose/core.yml.tmpl", "stack/anchor.yml.tmpl", "stack/group.tmpl", "gone.tmpl", "../outside.tmpl"}); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string][]string{
		"app.token":        {"door", "web"},
		"app.pasted":       {"door", "second"},
		"app.inner.both":   {"stack/group", "worker"},
		"app.inner.master": {"stack/group"},
		"stray":            {"stack/compose/core.yml"},
	} {
		if got := find(t, c, name).Readers; !slices.Equal(got, want) {
			t.Errorf("%s: readers = %v, want %v", name, got, want)
		}
	}
}

func TestDate_String(t *testing.T) {
	day := time.Date(2026, 5, 17, 12, 0, 0, 0, time.Local)
	for want, d := range map[string]Date{
		"unknown":               {},
		"2026-05-17":            {At: day},
		"2026-05-17 or earlier": {At: day, OrEarlier: true},
	} {
		if d.String() != want {
			t.Errorf("%+v = %q, want %q", d, d.String(), want)
		}
	}
}
