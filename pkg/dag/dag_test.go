package dag

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func writeFiles(t *testing.T, root string, files map[string]string) {
	t.Helper()

	for name, content := range files {
		path := filepath.Join(root, filepath.FromSlash(name))

		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(path, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
}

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

func TestParseIncludesForms(t *testing.T) {
	root := t.TempDir()

	writeFiles(t, root, map[string]string{
		"a.c": "#include <stdio.h>\n" +
			"  #  include \"spaced.h\" // trailing comment\n" +
			"#include\t\"tab.h\"\n" +
			"// #include \"commented.h\" is not a directive\n" +
			"#define include_guard\n" +
			"#include MACRO_HEADER\n",
	})

	got, err := ParseIncludes(filepath.Join(root, "a.c"))
	if err != nil {
		t.Fatal(err)
	}

	want := []string{"stdio.h", "spaced.h", "tab.h"}

	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestTransitiveDependencies(t *testing.T) {
	root := t.TempDir()

	writeFiles(t, root, map[string]string{
		"src/main.c":     "#include <stdio.h>\n#include \"../common/util.h\"\n#include \"mod.h\"\n",
		"common/util.h":  "#include \"types.h\"\n",
		"common/types.h": "typedef int i32;\n",
		"include/mod.h":  "#include \"common/types.h\"\n",
	})

	g := NewGraph([]string{
		filepath.Join(root, "include"),
		root,
	})

	got, err := g.Dependencies(filepath.Join(root, "src", "main.c"))
	if err != nil {
		t.Fatal(err)
	}

	want := []string{
		filepath.Join(root, "common", "types.h"),
		filepath.Join(root, "common", "util.h"),
		filepath.Join(root, "include", "mod.h"),
	}

	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v\nwant %v", got, want)
	}
}

func TestIncludeCycleTerminates(t *testing.T) {
	root := t.TempDir()

	writeFiles(t, root, map[string]string{
		"main.c": "#include \"a.h\"\n",
		"a.h":    "#include \"b.h\"\n",
		"b.h":    "#include \"a.h\"\n",
	})

	got, err := NewGraph(nil).Dependencies(filepath.Join(root, "main.c"))
	if err != nil {
		t.Fatal(err)
	}

	if len(got) != 2 {
		t.Fatalf("expected a.h and b.h once each, got %v", got)
	}
}

func TestAngleIncludeSkipsSourceDirectory(t *testing.T) {
	root := t.TempDir()

	// <local.h> must only be searched in -I directories, as GCC does.
	writeFiles(t, root, map[string]string{
		"main.c":  "#include <local.h>\n",
		"local.h": "",
	})

	got, err := NewGraph(nil).Dependencies(filepath.Join(root, "main.c"))
	if err != nil {
		t.Fatal(err)
	}

	if len(got) != 0 {
		t.Fatalf("expected no dependencies, got %v", got)
	}

	got, err = NewGraph([]string{root}).Dependencies(filepath.Join(root, "main.c"))
	if err != nil {
		t.Fatal(err)
	}

	if len(got) != 1 {
		t.Fatalf("expected local.h through -I, got %v", got)
	}
}

func TestMissingSourceReturnsError(t *testing.T) {
	if _, err := BuildNode(filepath.Join(t.TempDir(), "missing.c")); err == nil {
		t.Fatal("expected an error for a missing file")
	}
}
