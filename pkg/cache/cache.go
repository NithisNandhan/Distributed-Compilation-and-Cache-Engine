package cache

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"sort"
)

const CacheDir = "cache_data"

func ComputeHash(filePath string, dependencies []string, compilerFlags []string) (string, error) {
	h := sha256.New()

	content, err := os.ReadFile(filePath)
	if err != nil {
		return "", err
	}

	h.Write([]byte(filePath))
	h.Write([]byte{0})
	h.Write(content)
	h.Write([]byte{0})

	sort.Strings(dependencies)

	for _, dependency := range dependencies {
		content, err := os.ReadFile(dependency)
		if err != nil {
			return "", err
		}

		h.Write([]byte(dependency))
		h.Write([]byte{0})
		h.Write(content)
		h.Write([]byte{0})
	}

	h.Write([]byte("FLAGS"))
	h.Write([]byte{0})

	for _, flag := range compilerFlags {
		h.Write([]byte(flag))
		h.Write([]byte{0})
	}

	return hex.EncodeToString(h.Sum(nil)), nil
}

func Get(hash string) ([]byte, bool, error) {
	objectFile := filepath.Join(CacheDir, hash+".o")

	data, err := os.ReadFile(objectFile)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, false, nil
		}

		return nil, false, err
	}

	return data, true, nil
}

func Put(hash string, objectData []byte) error {
	err := os.MkdirAll(CacheDir, 0755)
	if err != nil {
		return err
	}

	objectFile := filepath.Join(CacheDir, hash+".o")

	return os.WriteFile(objectFile, objectData, 0644)
}
