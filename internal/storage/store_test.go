package storage

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/972579/open-image-mcp/internal/testutil"
)

// TestDeleteKeepsOtherLines checks Delete removes exactly one record and its
// gallery file, leaves every other history line as it was (malformed ones
// included), and never touches the output copy.
func TestDeleteKeepsOtherLines(t *testing.T) {
	dir := t.TempDir()
	hist := filepath.Join(dir, "history.jsonl")
	s := New(hist)
	png := testutil.PNG(8, 8)
	out, gallery := filepath.Join(dir, "out"), filepath.Join(dir, "gallery")

	first, err := s.Save([]Blob{{Data: png}}, out, gallery, "a", Meta{Kind: "generate", Source: "mcp", Prompt: "一", Model: "m"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Save([]Blob{{Data: png}}, gallery, gallery, "b", Meta{Kind: "generate", Source: "debug", Prompt: "二", Model: "m"}); err != nil {
		t.Fatal(err)
	}
	// A line another version wrote that this one cannot parse must survive.
	f, err := os.OpenFile(hist, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	f.WriteString("not json\n")
	f.Close()

	total, recs, err := s.List(Query{Keyword: "一"})
	if err != nil || total != 1 {
		t.Fatalf("list: %d %v", total, err)
	}
	rec, err := s.Delete(recs[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if rec.Path != first[0].GalleryPath || rec.OutputPath != first[0].Path {
		t.Fatalf("deleted record = %+v", rec)
	}
	if _, err := os.Stat(first[0].GalleryPath); !os.IsNotExist(err) {
		t.Errorf("gallery file kept: %v", err)
	}
	if _, err := os.Stat(first[0].Path); err != nil {
		t.Errorf("output file removed: %v", err)
	}
	data, _ := os.ReadFile(hist)
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) != 2 || !strings.Contains(lines[0], `"prompt":"二"`) || lines[1] != "not json" {
		t.Fatalf("history after delete:\n%s", data)
	}
	if _, err := s.Delete(rec.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("deleting twice: %v", err)
	}
}

// TestHistorySharedByProcesses checks that no record is lost when one process
// adds images while another deletes some. Two Stores on the same file stand in
// for the processes: they share no mutex, only the lock file.
func TestHistorySharedByProcesses(t *testing.T) {
	const n = 60
	dir := t.TempDir()
	hist := filepath.Join(dir, "history.jsonl")
	writer, deleter := New(hist), New(hist)
	png := testutil.PNG(4, 4)
	save := func(s *Store, prompt string) string {
		saved, err := s.Save([]Blob{{Data: png}}, dir, dir, "a", Meta{Kind: "generate", Prompt: prompt, Model: "m"})
		if err != nil {
			t.Error(err)
			return ""
		}
		return saved[0].ID
	}
	var old []string
	for range n {
		old = append(old, save(deleter, "old"))
	}

	var wg sync.WaitGroup
	wg.Go(func() {
		for range n {
			save(writer, "new")
		}
	})
	wg.Go(func() {
		for _, id := range old {
			if _, err := deleter.Delete(id); err != nil {
				t.Errorf("delete %s: %v", id, err)
			}
		}
	})
	wg.Wait()
	total, recs, err := writer.List(Query{Limit: 200})
	if err != nil || total != n {
		t.Fatalf("%d records left, want the %d new ones (err %v)", total, n, err)
	}
	for _, r := range recs {
		if r.Prompt != "new" {
			t.Errorf("deleted record is back: %+v", r)
		}
	}
}
