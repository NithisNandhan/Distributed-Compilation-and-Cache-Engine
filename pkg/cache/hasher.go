package cache

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
)

func ComputeHash(filePath string) (string, error) {
	content, err := os.ReadFile(filePath)
	if err != nil {
		return "", err
	}
	hasher := sha256.New()
	hasher.Write(content)
	return hex.EncodeToString(hasher.Sum(nil)), nil
}