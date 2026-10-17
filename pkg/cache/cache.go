package cache

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"sort"
)

const CacheDir = "cache_data"

// File is a named input that takes part in a fingerprint.
type File struct {
	Name    string
	Content []byte
}

// Input is everything that can change the object file GCC produces.
type Input struct {
	Source        File
	Dependencies  []File
	CompilerFlags []string
	Toolchain     string
}

// Fingerprint returns the SHA-256 cache key for a compilation. Dependencies
// are hashed in name order so the key does not depend on discovery order.
func Fingerprint(in Input) string {
	h := sha256.New()

	write := func(parts ...[]byte) {
		for _, part := range parts {
			h.Write(part)
			h.Write([]byte{0})
		}
	}

	write([]byte("SOURCE"), []byte(in.Source.Name), in.Source.Content)

	deps := make([]File, len(in.Dependencies))
	copy(deps, in.Dependencies)
	sort.Slice(deps, func(i, j int) bool { return deps[i].Name < deps[j].Name })

	for _, dep := range deps {
		write([]byte("DEP"), []byte(dep.Name), dep.Content)
	}

	write([]byte("FLAGS"))
	for _, flag := range in.CompilerFlags {
		write([]byte(flag))
	}

	write([]byte("TOOLCHAIN"), []byte(in.Toolchain))

	return hex.EncodeToString(h.Sum(nil))
}

// ComputeHash fingerprints a source file and its dependencies straight from
// disk. It does not modify the dependencies slice.
func ComputeHash(filePath string, dependencies []string, compilerFlags []string) (string, error) {
	content, err := os.ReadFile(filePath)
	if err != nil {
		return "", err
	}

	in := Input{
		Source:        File{Name: filePath, Content: content},
		CompilerFlags: compilerFlags,
	}

	for _, dependency := range dependencies {
		data, err := os.ReadFile(dependency)
		if err != nil {
			return "", err
		}

		in.Dependencies = append(in.Dependencies, File{Name: dependency, Content: data})
	}

	return Fingerprint(in), nil
}

// Store is a content-addressed object cache on the local disk.
type Store struct {
	Dir string
}

func New(dir string) *Store {
	return &Store{Dir: dir}
}

func (s *Store) path(hash string) string {
	return filepath.Join(s.Dir, hash+".o")
}

func (s *Store) Get(hash string) ([]byte, bool, error) {
	data, err := os.ReadFile(s.path(hash))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, false, nil
		}

		return nil, false, err
	}

	return data, true, nil
}

// Put writes the object to a temporary file and renames it into place, so
// a crash or a concurrent reader never sees a half-written cache entry.
func (s *Store) Put(hash string, objectData []byte) error {
	if err := os.MkdirAll(s.Dir, 0755); err != nil {
		return err
	}

	tmp, err := os.CreateTemp(s.Dir, hash+".*.tmp")
	if err != nil {
		return err
	}

	tmpName := tmp.Name()

	if _, err := tmp.Write(objectData); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return err
	}

	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return err
	}

	if err := os.Rename(tmpName, s.path(hash)); err != nil {
		os.Remove(tmpName)

		// Another build stored the same key first; its content is identical.
		if _, statErr := os.Stat(s.path(hash)); statErr == nil {
			return nil
		}

		return err
	}

	return nil
}

var defaultStore = New(CacheDir)

func Get(hash string) ([]byte, bool, error) {
	return defaultStore.Get(hash)
}

func Put(hash string, objectData []byte) error {
	return defaultStore.Put(hash, objectData)
}
