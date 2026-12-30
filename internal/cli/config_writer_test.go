package cli

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/cameronsjo/forgectl/internal/config"
)

func TestConfigWriterLock_ConcurrentRereadModifyWritePreservesBothUpdates(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	ops := nativeConfigWriterOps()
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i, section := range []string{"[bench]\ntelemetry = true\n", "[workflow]\nstrip_globs = []\n"} {
		wg.Add(1)
		go func(i int, section string) {
			defer wg.Done()
			_, errs[i] = updateConfigLocked(path, ops, func(raw []byte) ([]byte, error) {
				return append(bytes.Clone(raw), []byte("\n"+section)...), nil
			})
		}(i, section)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("writer %d error = %v", i, err)
		}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"[bench]", "[workflow]"} {
		if strings.Count(string(data), want) != 1 {
			t.Fatalf("config missing exactly one %s:\n%s", want, data)
		}
	}
}

func twoPartyLockBarrier() func(string, func() error) error {
	var mu sync.Mutex
	arrived := 0
	release := make(chan struct{})
	return func(path string, fn func() error) error {
		mu.Lock()
		arrived++
		if arrived == 2 {
			close(release)
		}
		mu.Unlock()
		<-release
		return config.WithFileLock(path, fn)
	}
}

func runTopInitWriter(path string, lock func(string, func() error) error) error {
	ops := nativeConfigWriterOps()
	ops.withLock = lock
	_, err := updateConfigLocked(path, ops, func(raw []byte) ([]byte, error) {
		data := bytes.Clone(raw)
		for _, section := range initSections {
			if hasSection(data, section.name) {
				continue
			}
			if section.name == "" {
				data = append([]byte(section.template), data...)
			} else {
				data = append(data, []byte(section.template)...)
			}
		}
		return data, nil
	})
	return err
}

func TestConfigWriteLock_ConcurrentTopInitSerializesCleanly(t *testing.T) {
	path := filepath.Join(t.TempDir(), "forgectl", "config.toml")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	const existing = "# unrelated-sentinel\n[bench]\ntelemetry = true\n"
	if err := os.WriteFile(path, []byte(existing), 0o600); err != nil {
		t.Fatal(err)
	}
	barrier := twoPartyLockBarrier()
	errs := make([]error, 2)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); errs[0] = runTopInitWriter(path, barrier) }()
	go func() { defer wg.Done(); errs[1] = runTopInitWriter(path, barrier) }()
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("writer %d error = %v", i, err)
		}
	}
	raw, err := os.ReadFile(path) //nolint:gosec // test temp file path
	if err != nil {
		t.Fatal(err)
	}
	if _, err := config.DecodeStrict(raw); err != nil {
		t.Fatalf("serialized config is invalid TOML: %v\n%s", err, raw)
	}
	if strings.Count(string(raw), "# unrelated-sentinel") != 1 || strings.Count(string(raw), "\n[bench]\n") != 1 {
		t.Fatalf("unrelated preexisting bytes were not preserved exactly once:\n%s", raw)
	}
}

func TestConfigWriterLock_RereadsInsideLock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte("log_level = \"off\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ops := nativeConfigWriterOps()
	nativeLock := ops.withLock
	ops.withLock = func(path string, fn func() error) error {
		return nativeLock(path, func() error {
			if err := os.WriteFile(path, []byte("no_icons = true\n"), 0o600); err != nil {
				return err
			}
			return fn()
		})
	}
	_, err := updateConfigLocked(path, ops, func(raw []byte) ([]byte, error) {
		if !bytes.Contains(raw, []byte("no_icons = true")) {
			return nil, fmt.Errorf("render received stale pre-lock bytes: %q", raw)
		}
		return append(raw, []byte("[bench]\ntelemetry = true\n")...), nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
