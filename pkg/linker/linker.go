package linker

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Options controls how objects are linked.
type Options struct {
	// Compiler driver used for linking; "gcc" when empty.
	Compiler string
	// Extra flags passed to the link step (for example -lm).
	Flags []string
	// Key identifies the exact set of inputs. When it matches the key saved
	// by the previous successful link and the executable still exists, the
	// link is skipped. An empty key always links.
	Key string
}

func Link(objectData [][]byte, outputFile string) error {
	_, err := LinkWithOptions(objectData, outputFile, Options{})
	return err
}

func manifestPath(outputFile string) string {
	return outputFile + ".linkkey"
}

// outputExists accounts for GCC on Windows appending .exe to the name.
func outputExists(outputFile string) bool {
	for _, candidate := range []string{outputFile, outputFile + ".exe"} {
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return true
		}
	}

	return false
}

// UpToDate reports whether the executable was already linked from the
// inputs identified by key.
func UpToDate(outputFile, key string) bool {
	if key == "" || !outputExists(outputFile) {
		return false
	}

	saved, err := os.ReadFile(manifestPath(outputFile))

	return err == nil && strings.TrimSpace(string(saved)) == key
}

// LinkWithOptions links the objects and reports whether the link was
// skipped because the executable was already up to date.
func LinkWithOptions(objectData [][]byte, outputFile string, opts Options) (bool, error) {
	if UpToDate(outputFile, opts.Key) {
		return true, nil
	}

	// A failed link must not leave a key that marks the old binary as current.
	os.Remove(manifestPath(outputFile))

	tempDir, err := os.MkdirTemp("", "linker-*")
	if err != nil {
		return false, err
	}
	defer os.RemoveAll(tempDir)

	var objectFiles []string

	for i, data := range objectData {
		objectFile := filepath.Join(tempDir, fmt.Sprintf("object_%d.o", i))

		if err := os.WriteFile(objectFile, data, 0644); err != nil {
			return false, err
		}

		objectFiles = append(objectFiles, objectFile)
	}

	compiler := opts.Compiler
	if compiler == "" {
		compiler = "gcc"
	}

	args := append(objectFiles, "-o", outputFile)
	args = append(args, opts.Flags...)

	cmd := exec.Command(compiler, args...)

	var stderr bytes.Buffer
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		return false, fmt.Errorf("%v: %s", err, strings.TrimSpace(stderr.String()))
	}

	if opts.Key != "" {
		if err := os.WriteFile(manifestPath(outputFile), []byte(opts.Key), 0644); err != nil {
			return false, err
		}
	}

	return false, nil
}
