package linker

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
)

func Link(objectData [][]byte, outputFile string) error {
	tempDir, err := os.MkdirTemp("", "linker-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tempDir)

	var objectFiles []string

	for i, data := range objectData {
		objectFile := filepath.Join(
			tempDir,
			fmt.Sprintf("object_%d.o", i),
		)

		err := os.WriteFile(objectFile, data, 0644)
		if err != nil {
			return err
		}

		objectFiles = append(objectFiles, objectFile)
	}

	args := append(objectFiles, "-o", outputFile)

	cmd := exec.Command("gcc", args...)

	return cmd.Run()
}
