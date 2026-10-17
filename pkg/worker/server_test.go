package worker

import (
	"context"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"compilerDesignProject/pkg/rpc"
)

func requireGCC(t *testing.T) {
	t.Helper()

	if _, err := exec.LookPath("gcc"); err != nil {
		t.Skip("gcc not installed")
	}
}

func TestSafePathRejectsEscapes(t *testing.T) {
	dir := t.TempDir()

	for _, bad := range []string{"../evil.c", "a/../../evil.h", "/etc/passwd", "C:/Windows/x.h", ""} {
		if _, err := safePath(dir, bad); err == nil {
			t.Errorf("expected %q to be rejected", bad)
		}
	}

	got, err := safePath(dir, "include/sub/a.h")
	if err != nil {
		t.Fatal(err)
	}

	if want := filepath.Join(dir, "include", "sub", "a.h"); got != want {
		t.Fatalf("got %s, want %s", got, want)
	}
}

func TestCompilerFor(t *testing.T) {
	cases := map[string]string{"a.c": "gcc", "b.cpp": "g++", "c.CC": "g++", "d.cxx": "g++"}

	for name, want := range cases {
		if got := CompilerFor(name); got != want {
			t.Errorf("%s: got %s, want %s", name, got, want)
		}
	}
}

func TestCompileTaskWithNestedTree(t *testing.T) {
	requireGCC(t)

	s := NewServer("test", 2)

	res, err := s.CompileTask(context.Background(), &rpc.CompileRequest{
		TaskId:         "src/main.c",
		SourceFilename: "src/main.c",
		SourceContent:  []byte("#include \"../common/util.h\"\n#include \"mod.h\"\nint run(void){return twice(MOD);}\n"),
		CompilerFlags:  []string{"-O2", "-Iinclude"},
		Dependencies: []*rpc.SourceFile{
			{Filename: "common/util.h", Content: []byte("static inline int twice(int x){return 2*x;}\n")},
			{Filename: "include/mod.h", Content: []byte("#define MOD 21\n")},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	if !res.Success {
		t.Fatalf("compilation failed: %s", res.Stderr)
	}

	if len(res.ObjectData) == 0 || res.WorkerId != "test" {
		t.Fatalf("unexpected response: %d bytes, worker %q", len(res.ObjectData), res.WorkerId)
	}
}

func TestCompileTaskReportsCompilerErrors(t *testing.T) {
	requireGCC(t)

	s := NewServer("test", 1)

	res, err := s.CompileTask(context.Background(), &rpc.CompileRequest{
		SourceFilename: "bad.c",
		SourceContent:  []byte("int main(void) { return 0 }\n"),
	})
	if err != nil {
		t.Fatal(err)
	}

	if res.Success || !strings.Contains(res.Stderr, "bad.c") {
		t.Fatalf("expected a failure that names bad.c, got success=%v stderr=%q", res.Success, res.Stderr)
	}
}

func TestCompileTaskRejectsUnsafePaths(t *testing.T) {
	s := NewServer("test", 1)

	res, err := s.CompileTask(context.Background(), &rpc.CompileRequest{
		SourceFilename: "main.c",
		SourceContent:  []byte("int x;"),
		Dependencies:   []*rpc.SourceFile{{Filename: "../../outside.h", Content: []byte("")}},
	})
	if err != nil {
		t.Fatal(err)
	}

	if res.Success || !strings.Contains(res.Stderr, "unsafe path") {
		t.Fatalf("expected an unsafe path rejection, got %+v", res)
	}
}

func TestHealthReportsCapacity(t *testing.T) {
	s := NewServer("w1", 3)

	res, err := s.Health(context.Background(), &rpc.HealthRequest{})
	if err != nil {
		t.Fatal(err)
	}

	if res.WorkerId != "w1" || res.MaxJobs != 3 || res.Toolchain == "" {
		t.Fatalf("unexpected health response: %+v", res)
	}
}
