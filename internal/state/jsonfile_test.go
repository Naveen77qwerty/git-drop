package state

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type doc struct {
	Name  string            `json:"name"`
	Count int               `json:"count"`
	Tags  map[string]string `json:"tags,omitempty"`
}

func TestRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "doc.json")
	want := doc{Name: "x", Count: 3, Tags: map[string]string{"b": "2", "a": "1"}}
	if err := WriteJSONAtomic(path, want, 0o600); err != nil {
		t.Fatal(err)
	}
	var got doc
	if err := ReadJSON(path, &got); err != nil {
		t.Fatal(err)
	}
	if got.Name != want.Name || got.Count != want.Count || got.Tags["a"] != "1" || got.Tags["b"] != "2" {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func TestOutputIsIndentedDeterministicWithTrailingNewline(t *testing.T) {
	dir := t.TempDir()
	v := doc{Name: "x", Count: 1, Tags: map[string]string{"b": "2", "a": "1", "c": "3"}}
	p1, p2 := filepath.Join(dir, "1.json"), filepath.Join(dir, "2.json")
	for _, p := range []string{p1, p2} {
		if err := WriteJSONAtomic(p, v, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	b1, _ := os.ReadFile(p1)
	b2, _ := os.ReadFile(p2)
	if !bytes.Equal(b1, b2) {
		t.Error("output is not deterministic")
	}
	if !bytes.HasSuffix(b1, []byte("}\n")) {
		t.Errorf("missing trailing newline: %q", b1)
	}
	if !strings.Contains(string(b1), "\n  \"name\": \"x\"") {
		t.Errorf("not indented with two spaces:\n%s", b1)
	}
	if strings.Index(string(b1), `"a"`) > strings.Index(string(b1), `"b"`) {
		t.Error("map keys are not sorted")
	}
}

func TestFileModeIsExactAndReplacedOnOverwrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "doc.json")
	for _, mode := range []fs.FileMode{0o600, 0o644, 0o600} {
		if err := WriteJSONAtomic(path, doc{Name: "m"}, mode); err != nil {
			t.Fatal(err)
		}
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != mode {
			t.Errorf("mode = %v, want %v", info.Mode().Perm(), mode)
		}
	}
}

func TestNoTemporaryFilesRemain(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "doc.json")
	for i := 0; i < 3; i++ {
		if err := WriteJSONAtomic(path, doc{Count: i}, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 || entries[0].Name() != "doc.json" {
		t.Errorf("unexpected directory contents: %v", entries)
	}
}

func TestEncodeFailureKeepsPriorFileAndLeavesNoTemp(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "doc.json")
	if err := WriteJSONAtomic(path, doc{Name: "original"}, 0o600); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(path)

	err := WriteJSONAtomic(path, map[string]any{"bad": make(chan int)}, 0o600)
	if err == nil {
		t.Fatal("expected an encode error")
	}
	after, _ := os.ReadFile(path)
	if !bytes.Equal(before, after) {
		t.Error("prior file was modified by a failed write")
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Errorf("temporary file left behind: %v", entries)
	}
}

func TestRenameFailureKeepsTargetAndCleansUp(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "doc.json")
	if err := os.Mkdir(target, 0o700); err != nil { // renaming a file over a directory fails
		t.Fatal(err)
	}
	if err := WriteJSONAtomic(target, doc{Name: "x"}, 0o600); err == nil {
		t.Fatal("expected a rename error")
	}
	if info, err := os.Stat(target); err != nil || !info.IsDir() {
		t.Errorf("target directory was disturbed: %v", err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Errorf("temporary file left behind: %v", entries)
	}
}

func TestUnwritableDirectoryKeepsPriorFile(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("permissions are not enforced for root")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "doc.json")
	if err := WriteJSONAtomic(path, doc{Name: "original"}, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(dir, 0o700)

	if err := WriteJSONAtomic(path, doc{Name: "new"}, 0o600); err == nil {
		t.Fatal("expected a write error")
	}
	var got doc
	if err := ReadJSON(path, &got); err != nil || got.Name != "original" {
		t.Errorf("prior file changed: %+v, %v", got, err)
	}
}

func TestMissingDirectoryIsAnError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nope", "doc.json")
	err := WriteJSONAtomic(path, doc{}, 0o600)
	if !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("err = %v, want fs.ErrNotExist", err)
	}
}

func TestReadMissingFileWrapsNotExist(t *testing.T) {
	var d doc
	err := ReadJSON(filepath.Join(t.TempDir(), "missing.json"), &d)
	if !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("err = %v, want fs.ErrNotExist", err)
	}
}

func TestReadMalformedJSON(t *testing.T) {
	cases := map[string]string{
		"truncated":     `{"name":`,
		"trailing data": `{"name":"x"} {"name":"y"}`,
		"wrong type":    `{"name": 5}`,
		"empty":         ``,
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "doc.json")
			if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			var d doc
			err := ReadJSON(path, &d)
			if err == nil {
				t.Fatal("expected an error")
			}
			if !strings.Contains(err.Error(), path) {
				t.Errorf("error should name the file: %v", err)
			}
		})
	}
}

func TestErrorsNameOperationAndPathButNotContents(t *testing.T) {
	path := filepath.Join(t.TempDir(), "doc.json")
	secret := "hunter2-super-secret"
	if err := os.WriteFile(path, []byte(`{"name": 12, "token": "`+secret+`"`), 0o600); err != nil {
		t.Fatal(err)
	}
	var d doc
	err := ReadJSON(path, &d)
	if err == nil {
		t.Fatal("expected an error")
	}
	msg := err.Error()
	if strings.Contains(msg, secret) {
		t.Errorf("error leaks file contents: %v", msg)
	}
	if !strings.Contains(msg, "read") || !strings.Contains(msg, path) {
		t.Errorf("error should name operation and path: %v", msg)
	}
	werr := WriteJSONAtomic(filepath.Join(t.TempDir(), "x", "doc.json"), doc{}, 0o600)
	if werr == nil || !strings.Contains(werr.Error(), "write") {
		t.Errorf("write error should name the operation: %v", werr)
	}
}

func TestUnknownFieldsAreTolerated(t *testing.T) {
	// State files may carry fields from a newer minor version; schema-version
	// checks belong to the store, not to the file reader.
	path := filepath.Join(t.TempDir(), "doc.json")
	if err := os.WriteFile(path, []byte(`{"name":"x","future_field":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var d doc
	if err := ReadJSON(path, &d); err != nil || d.Name != "x" {
		t.Errorf("got %+v, %v", d, err)
	}
}
