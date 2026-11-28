package sessioncatalog

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCatalogTargetRevalidatesGenerationAndIdentity(t *testing.T) {
	for _, change := range []string{"append", "header", "file replacement", "directory replacement", "symlink", "generation", "source"} {
		t.Run(change, func(t *testing.T) {
			home := t.TempDir()
			folder := filepath.Join(home, "sessions", "2026")
			if err := os.MkdirAll(folder, 0o700); err != nil {
				t.Fatal(err)
			}
			const id = "11111111-1111-1111-1111-111111111111"
			name := "rollout-" + id + ".jsonl"
			path := filepath.Join(folder, name)
			header := fmt.Sprintf(`{"type":"session_meta","payload":{"id":%q}}`, id) + "\n"
			writeSession(t, path, header)
			var store Store
			roots := Roots(home, "")
			catalog := store.Read(roots)
			if len(catalog.Items) != 1 {
				t.Fatalf("catalog: %+v", catalog)
			}
			source := catalog.Items[0].Source
			switch change {
			case "append":
				file, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
				if err != nil {
					t.Fatal(err)
				}
				_, err = file.WriteString("{}\n")
				if closeErr := file.Close(); err != nil || closeErr != nil {
					t.Fatalf("append failed: %v, %v", err, closeErr)
				}
			case "header":
				writeSession(t, path, strings.Replace(header, id, "22222222-2222-2222-2222-222222222222", 1))
			case "file replacement", "symlink":
				if err := os.Rename(path, path+".old"); err != nil {
					t.Fatal(err)
				}
				if change == "file replacement" {
					writeSession(t, path, header)
				} else if err := os.Symlink(path+".old", path); err != nil {
					t.Fatal(err)
				}
			case "directory replacement":
				if err := os.Rename(folder, folder+"-old"); err != nil {
					t.Fatal(err)
				}
				if err := os.Mkdir(folder, 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.Rename(filepath.Join(folder+"-old", name), path); err != nil {
					t.Fatal(err)
				}
			case "generation":
				store.Read(roots)
			case "source":
				wrong := "22222222-2222-2222-2222-222222222222"
				source.ThreadID = &wrong
			}
			target, err := store.Target(catalog.Generation, source)
			if change == "append" {
				if err != nil || target.URL == nil || *target.URL != "codex://threads/"+id {
					t.Fatalf("append invalidated session: %+v %v", target, err)
				}
			} else if err == nil {
				t.Fatalf("accepted changed session: %+v", target)
			}
		})
	}
}

func TestCatalogHeaderReadIsBounded(t *testing.T) {
	path := filepath.Join(t.TempDir(), "large.jsonl")
	if err := os.WriteFile(path, bytes.Repeat([]byte{'x'}, maxHeader+8192), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, agent := range []string{"codex", "claude"} {
		file, err := openNoFollow(path)
		if err != nil {
			t.Fatal(err)
		}
		_, headerErr := recordHeader(file, agent)
		read, err := file.Seek(0, io.SeekCurrent)
		file.Close()
		if headerErr != headerInvalid || err != nil || read != maxHeader+1 {
			t.Fatalf("%s invalid header: read=%d, read error=%v, header error=%v", agent, read, err, headerErr)
		}
	}
}

func writeSession(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}
