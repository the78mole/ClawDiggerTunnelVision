package wake

// @relation(REV-002, REV-123, scope=file)

import (
	"os"
	"path/filepath"
	"testing"
)

func TestNotes(t *testing.T) {
	folder := Folder(t.TempDir())
	for _, name := range []string{"A/b", "a/B", "other/repo"} {
		if err := folder.Name(name); err != nil {
			t.Fatal(err)
		}
	}
	if err := folder.DropOthers([]string{"a/B"}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []bool{true, false} {
		if named, err := folder.Take("a/b"); named != want || err != nil {
			t.Error(named, err)
		}
	}
	if named, _ := folder.Take("other/repo"); named {
		t.Error("the note of a repository that is not active stays")
	}
}

func TestNoteThatCannotBeRemovedIsAnError(t *testing.T) {
	folder := t.TempDir()
	if err := os.MkdirAll(filepath.Join(folder, "a%2Fb", "x"), 0o700); err != nil {
		t.Fatal(err)
	}
	if named, err := Folder(folder).Take("a/b"); named || err == nil {
		t.Error("this would start a look again and again:", named, err)
	}
	if err := Folder(filepath.Join(folder, "missing")).DropOthers(nil); err == nil {
		t.Error("a missing folder")
	}
}
