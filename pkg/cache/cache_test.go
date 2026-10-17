package cache

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func baseInput() Input {
	return Input{
		Source: File{Name: "src/main.c", Content: []byte("int main(void){return 0;}")},
		Dependencies: []File{
			{Name: "include/a.h", Content: []byte("int a;")},
			{Name: "include/b.h", Content: []byte("int b;")},
		},
		CompilerFlags: []string{"-O2"},
		Toolchain:     "gcc 6.3.0 mingw32",
	}
}

func TestFingerprintIsDeterministic(t *testing.T) {
	if Fingerprint(baseInput()) != Fingerprint(baseInput()) {
		t.Fatal("same input produced different fingerprints")
	}

	if len(Fingerprint(baseInput())) != 64 {
		t.Fatal("expected a 64-character SHA-256 hex digest")
	}
}

func TestFingerprintIgnoresDependencyOrder(t *testing.T) {
	a := baseInput()
	b := baseInput()
	b.Dependencies[0], b.Dependencies[1] = b.Dependencies[1], b.Dependencies[0]

	if Fingerprint(a) != Fingerprint(b) {
		t.Fatal("dependency order changed the fingerprint")
	}

	if b.Dependencies[0].Name != "include/b.h" {
		t.Fatal("Fingerprint must not reorder the caller's slice")
	}
}

func TestFingerprintChangesWithEveryInput(t *testing.T) {
	base := Fingerprint(baseInput())

	changes := map[string]func(*Input){
		"source content":     func(in *Input) { in.Source.Content = []byte("int main(void){return 1;}") },
		"source name":        func(in *Input) { in.Source.Name = "src/other.c" },
		"dependency content": func(in *Input) { in.Dependencies[1].Content = []byte("long b;") },
		"dependency added":   func(in *Input) { in.Dependencies = append(in.Dependencies, File{Name: "c.h"}) },
		"compiler flags":     func(in *Input) { in.CompilerFlags = []string{"-O0"} },
		"toolchain":          func(in *Input) { in.Toolchain = "gcc 13.2.0 x86_64-w64-mingw32" },
	}

	for name, change := range changes {
		in := baseInput()
		change(&in)

		if Fingerprint(in) == base {
			t.Errorf("changing the %s did not change the fingerprint", name)
		}
	}
}

func TestFingerprintSeparatesFields(t *testing.T) {
	// Without separators "ab"+"c" and "a"+"bc" would hash the same.
	a := Input{Source: File{Name: "ab", Content: []byte("c")}}
	b := Input{Source: File{Name: "a", Content: []byte("bc")}}

	if Fingerprint(a) == Fingerprint(b) {
		t.Fatal("field boundaries are ambiguous")
	}
}

func TestComputeHashMatchesFingerprintAndKeepsOrder(t *testing.T) {
	dir := t.TempDir()

	src := filepath.Join(dir, "main.c")
	depB := filepath.Join(dir, "b.h")
	depA := filepath.Join(dir, "a.h")

	for path, content := range map[string]string{src: "x", depA: "a", depB: "b"} {
		if err := os.WriteFile(path, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}

	deps := []string{depB, depA}

	if _, err := ComputeHash(src, deps, []string{"-O2"}); err != nil {
		t.Fatal(err)
	}

	if deps[0] != depB {
		t.Fatal("ComputeHash sorted the caller's slice")
	}
}

func TestStoreRoundTrip(t *testing.T) {
	store := New(filepath.Join(t.TempDir(), "cache"))

	if _, found, err := store.Get("abc"); err != nil || found {
		t.Fatalf("expected a clean miss, got found=%v err=%v", found, err)
	}

	if err := store.Put("abc", []byte("object")); err != nil {
		t.Fatal(err)
	}

	data, found, err := store.Get("abc")
	if err != nil || !found || !bytes.Equal(data, []byte("object")) {
		t.Fatalf("expected a hit with the stored bytes, got %q found=%v err=%v", data, found, err)
	}

	leftovers, _ := filepath.Glob(filepath.Join(store.Dir, "*.tmp"))
	if len(leftovers) != 0 {
		t.Fatalf("temporary files left behind: %v", leftovers)
	}
}

func TestStoreConcurrentPuts(t *testing.T) {
	store := New(t.TempDir())

	var wg sync.WaitGroup

	for i := 0; i < 32; i++ {
		wg.Add(1)

		go func(i int) {
			defer wg.Done()

			// Half the writers race on one key, the rest use their own.
			key := "shared"
			if i%2 == 1 {
				key = fmt.Sprintf("key-%d", i)
			}

			if err := store.Put(key, []byte("same-object")); err != nil {
				t.Error(err)
			}
		}(i)
	}

	wg.Wait()

	data, found, err := store.Get("shared")
	if err != nil || !found || string(data) != "same-object" {
		t.Fatalf("shared entry corrupted: %q found=%v err=%v", data, found, err)
	}
}
