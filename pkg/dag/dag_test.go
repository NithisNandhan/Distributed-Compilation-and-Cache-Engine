package dag

import (
	"os"
	"path/filepath"
	"testing"
)

func TestBuildNode(t *testing.T) {
	tempDir := t.TempDir()

	headerPath := filepath.Join(tempDir, "helper.h")
	sourcePath := filepath.Join(tempDir, "main.c")

	err := os.WriteFile(
		headerPath,
		[]byte("int add(int a, int b);"),
		0644,
	)
	if err != nil {
		t.Fatal(err)
	}

	err = os.WriteFile(
		sourcePath,
		[]byte(`#include "helper.h"`),
		0644,
	)
	if err != nil {
		t.Fatal(err)
	}

	node, err := BuildNode(sourcePath)
	if err != nil {
		t.Fatal(err)
	}

	if len(node.Dependencies) != 1 {
		t.Fatalf(
			"expected 1 dependency, got %d",
			len(node.Dependencies),
		)
	}

	if node.Dependencies[0] != headerPath {
		t.Fatalf(
			"expected %s, got %s",
			headerPath,
			node.Dependencies[0],
		)
	}
}