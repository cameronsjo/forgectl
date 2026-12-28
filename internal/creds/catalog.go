// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

// Package creds lists the credentials a repository keeps in SOPS files and
// replaces one of them from start to finish. It works from names, line numbers
// and Git history. It decrypts nothing: a new value passes through on its way
// into the SOPS writer, and the repository's own scripts test the live service.
package creds

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/cameronsjo/forgectl/internal/lazyregexp"
	"github.com/cameronsjo/forgectl/internal/yamlsafe"
)

// CatalogFile is the file at the root of a repository that says what its
// encrypted files cannot: who has to act to replace each credential.
const CatalogFile = "credential-catalog.yaml"

const (
	maxCatalogBytes = 1 << 20
	maxStoreBytes   = 4 << 20
)

// Who says whose move a replacement is.
type Who string

const (
	// WhoSelf means both ends are the owner's, so nothing needs pasting.
	WhoSelf Who = "self"
	// WhoYou means a person makes the new value somewhere else.
	WhoYou Who = "you"
	// WhoRemove means the credential is on its way out.
	WhoRemove Who = "remove"
	// WhoLocked means a wrong move locks the owner out or makes data unreadable.
	WhoLocked Who = "locked"
	// WhoSetting means the entry is not a secret.
	WhoSetting Who = "setting"
	// WhoUnsorted is a name in a store that the catalogue does not mention.
	WhoUnsorted Who = "unsorted"
)

// Groups is every Who in the order the list shows them.
func Groups() []Who {
	return []Who{WhoYou, WhoSelf, WhoRemove, WhoLocked, WhoSetting, WhoUnsorted}
}

// Entry is one credential, by name. It never holds a value.
type Entry struct {
	Name    string
	Store   string
	Who     Who
	Change  string
	Make    string
	From    string
	Expires string
	Hold    string
	Note    string

	// Line is the slot's line in its store, for Git history.
	Line int
	// Changed is when that line last changed. The zero time means unknown.
	Changed Date
	// Readers names what reads the slot, as far as the templates show.
	Readers []string
}

// ExpiresOn is the expiry date, when the catalogue gives one.
func (e Entry) ExpiresOn() (time.Time, bool) {
	t, err := time.ParseInLocation("2006-01-02", e.Expires, time.Local)
	return t, err == nil
}

// ExpiresSoon reports whether the credential has expired or will within a month.
func (e Entry) ExpiresSoon(now time.Time) bool {
	t, ok := e.ExpiresOn()
	return ok && t.Before(now.AddDate(0, 1, 0))
}

// Slot reports whether a new value and a deploy are the whole change.
func (e Entry) Slot() bool { return e.Change == "slot" }

// Catalog is every credential the stores and the catalogue name.
type Catalog struct {
	Root    string
	Stores  []string
	Entries []Entry
	// After is what to do by hand once a replacement is live, in the
	// repository's own words. It may be empty.
	After string
}

// ErrNoCatalog means the directory holds no catalogue file.
var ErrNoCatalog = errors.New("no " + CatalogFile + " there")

// Load reads the catalogue and the stores it lists. History and readers are
// separate, because they cost a Git call and a walk of the templates.
func Load(root string) (*Catalog, error) {
	// Rooted reads: a link in the repository can't lead out of it.
	dir, err := os.OpenRoot(root)
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrNoCatalog
	}
	if err != nil {
		return nil, fmt.Errorf("open the repository: %w", err)
	}
	defer func() { _ = dir.Close() }()
	data, err := dir.ReadFile(CatalogFile)
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrNoCatalog
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", CatalogFile, err)
	}
	doc, err := yamlsafe.Parse(data, maxCatalogBytes)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", CatalogFile, err)
	}
	top := yamlsafe.Root(doc)
	stores := child(top, "stores")
	if stores == nil || stores.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("%s has no `stores:` mapping", CatalogFile)
	}

	c := &Catalog{Root: root}
	if after := child(top, "after"); after != nil {
		c.After = strings.TrimSpace(after.Value)
	}
	for i := 0; i+1 < len(stores.Content); i += 2 {
		store := stores.Content[i].Value
		if !filepath.IsLocal(store) {
			return nil, fmt.Errorf("%s names a store outside the repository", CatalogFile)
		}
		entries, err := loadStore(dir, store, stores.Content[i+1])
		if err != nil {
			return nil, err
		}
		c.Stores = append(c.Stores, store)
		c.Entries = append(c.Entries, entries...)
	}
	sort.SliceStable(c.Entries, func(i, j int) bool { return c.Entries[i].Name < c.Entries[j].Name })
	return c, nil
}

func loadStore(dir *os.Root, store string, listed *yaml.Node) ([]Entry, error) {
	data, err := dir.ReadFile(store)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", store, err)
	}
	names, err := storeNames(data)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", store, err)
	}
	entries := make([]Entry, 0, len(names))
	for _, n := range names {
		e := Entry{Name: n.name, Store: store, Line: n.line, Who: WhoUnsorted}
		if fields := child(listed, n.name); fields != nil {
			e.fill(fields)
		}
		entries = append(entries, e)
	}
	return entries, nil
}

func (e *Entry) fill(fields *yaml.Node) {
	get := func(key string) string {
		if v := child(fields, key); v != nil {
			return strings.TrimSpace(v.Value)
		}
		return ""
	}
	if who := Who(get("who")); slices.Contains(Groups(), who) {
		e.Who = who
	}
	e.Change, e.Make, e.From = get("change"), get("make"), get("from")
	e.Expires, e.Hold, e.Note = get("expires"), get("hold"), get("note")
}

type storeName struct {
	name string
	line int
}

// storeNames lists the scalar slots of a SOPS document as dotted names, with
// the line each sits on. SOPS leaves key names in the clear.
func storeNames(data []byte) ([]storeName, error) {
	doc, err := yamlsafe.Parse(data, maxStoreBytes)
	if err != nil {
		return nil, err
	}
	top := yamlsafe.Root(doc)
	if child(top, "sops") == nil {
		return nil, errors.New("it has no `sops:` block, so it is not a SOPS file")
	}
	var names []storeName
	var walk func(n *yaml.Node, prefix string)
	walk = func(n *yaml.Node, prefix string) {
		for i := 0; i+1 < len(n.Content); i += 2 {
			key, value := n.Content[i], n.Content[i+1]
			if prefix == "" && key.Value == "sops" {
				continue
			}
			name := prefix + key.Value
			if value.Kind == yaml.MappingNode {
				walk(value, name+".")
				continue
			}
			names = append(names, storeName{name: name, line: key.Line})
		}
	}
	walk(top, "")
	return names, nil
}

func child(n *yaml.Node, key string) *yaml.Node {
	if n == nil || n.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		if n.Content[i].Value == key {
			return n.Content[i+1]
		}
	}
	return nil
}

// Find returns the entry with that name, and refuses a name that two slots
// share: picking one could replace the wrong credential. The error names close
// matches, and never the argument: a value pasted into the name's place must
// not be echoed.
func (c *Catalog) Find(name string) (Entry, error) {
	var same []Entry
	for _, e := range c.Entries {
		if e.Name == name {
			same = append(same, e)
		}
	}
	switch len(same) {
	case 0:
	case 1:
		return same[0], nil
	default:
		var at []string
		for _, e := range same {
			at = append(at, fmt.Sprintf("%s line %d", e.Store, e.Line))
		}
		return Entry{}, fmt.Errorf("more than one credential has that name: %s. Rename one, so this can't change the wrong one", strings.Join(at, ", "))
	}
	var near []string
	if len(name) >= 3 {
		for _, e := range c.Entries {
			if strings.Contains(e.Name, name) {
				near = append(near, e.Name)
			}
		}
	}
	if len(near) == 0 {
		return Entry{}, errors.New("no credential has that name; `forgectl creds list` prints them all")
	}
	if len(near) > 5 {
		near = append(near[:5], "...")
	}
	return Entry{}, fmt.Errorf("no credential has exactly that name; close ones: %s", strings.Join(near, ", "))
}

// CanReplace says why this command will not replace a credential, or nil.
func (e Entry) CanReplace() error {
	switch {
	case e.Who == WhoLocked:
		return fmt.Errorf("credential %s is locked: a wrong move there locks you out or makes data unreadable. Change it by hand, with its runbook", e.Name)
	case e.Hold != "":
		return fmt.Errorf("credential %s is on hold: %s", e.Name, e.Hold)
	case e.Who == WhoUnsorted:
		return fmt.Errorf("credential %s has no line in %s; add one first", e.Name, CatalogFile)
	case !e.Slot():
		return fmt.Errorf("credential %s needs a change in more than one place, so it can't be done in one step yet", e.Name)
	case e.Make != "" && e.Make != MakeHex32:
		return fmt.Errorf("credential %s asks for a kind of value this version can't make", e.Name)
	}
	return nil
}

var (
	appdataRE  = lazyregexp.New(`(?:^|/)appdata/([^/]+)/`)
	serviceRE  = lazyregexp.New(`^  ([A-Za-z0-9][A-Za-z0-9_.-]*):(?:\s+&\S+)?(?:\s+#.*)?\s*$`)
	topLevelRE = lazyregexp.New(`^([A-Za-z0-9_-]+):`)
	dottedRE   = lazyregexp.New(`\$secrets((?:\.[A-Za-z_][A-Za-z0-9_-]*)+)`)
	digRE      = lazyregexp.New(`\bdig((?:\s+"[^"]*")+)\s+\(?\$secrets`)
	indexRE    = lazyregexp.New(`\bindex\s+\$secrets((?:\s+"[^"]*")+)`)
	quotedRE   = lazyregexp.New(`"([^"]*)"`)
)

// AddReaders fills Readers from the repository's tracked templates.
func (c *Catalog) AddReaders(files []string) error {
	dir, err := os.OpenRoot(c.Root)
	if err != nil {
		return fmt.Errorf("open the repository: %w", err)
	}
	defer func() { _ = dir.Close() }()
	found := make(map[string]map[string]bool, len(c.Entries))
	for _, file := range files {
		if !filepath.IsLocal(file) {
			continue
		}
		data, err := dir.ReadFile(file)
		if errors.Is(err, os.ErrNotExist) {
			continue // tracked, and deleted in this checkout
		}
		if err != nil {
			return fmt.Errorf("read %s: %w", file, err)
		}
		c.scanTemplate(file, string(data), found)
	}
	for i := range c.Entries {
		readers := make([]string, 0, len(found[c.Entries[i].Name]))
		for r := range found[c.Entries[i].Name] {
			readers = append(readers, r)
		}
		sort.Strings(readers)
		c.Entries[i].Readers = readers
	}
	return nil
}

func (c *Catalog) scanTemplate(file, text string, found map[string]map[string]bool) {
	fixed := ""
	if m := appdataRE.FindStringSubmatch(file); m != nil {
		fixed = m[1]
	}
	stem := strings.TrimSuffix(filepath.ToSlash(file), ".tmpl")
	inServices, service := false, ""
	for line := range strings.Lines(text) {
		line = strings.TrimRight(line, "\r\n")
		if m := topLevelRE.FindStringSubmatch(line); m != nil {
			inServices, service = m[1] == "services", ""
		} else if m := serviceRE.FindStringSubmatch(line); m != nil && inServices {
			service = m[1]
		}
		if strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		for _, ref := range references(line) {
			reader := fixed
			if reader == "" {
				reader = service
			}
			if reader == "" {
				reader = stem
			}
			for _, e := range c.Entries {
				if e.Name == ref || strings.HasPrefix(e.Name, ref+".") {
					if found[e.Name] == nil {
						found[e.Name] = map[string]bool{}
					}
					found[e.Name][reader] = true
				}
			}
		}
	}
}

// references lists the dotted names a template line reads. A reference to a
// whole group counts for everything in it.
func references(line string) []string {
	var refs []string
	for _, m := range dottedRE.FindAllStringSubmatch(line, -1) {
		refs = append(refs, m[1][1:])
	}
	for _, m := range digRE.FindAllStringSubmatch(line, -1) {
		// The last quoted word is dig's default, not part of the path.
		if parts := quoted(m[1]); len(parts) > 1 {
			refs = append(refs, strings.Join(parts[:len(parts)-1], "."))
		}
	}
	for _, m := range indexRE.FindAllStringSubmatch(line, -1) {
		refs = append(refs, strings.Join(quoted(m[1]), "."))
	}
	return refs
}

func quoted(s string) []string {
	var parts []string
	for _, m := range quotedRE.FindAllStringSubmatch(s, -1) {
		parts = append(parts, m[1])
	}
	return parts
}
