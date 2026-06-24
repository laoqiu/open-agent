package memory

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
)

// MarkdownFileMemory stores each memory entry as a human-readable markdown file
// with a small frontmatter header, under baseDir/{userID}/.
//
// Search is keyword-based for now (case-insensitive substring match). Semantic
// search via local embeddings is a later enhancement.
type MarkdownFileMemory struct {
	baseDir string
}

// NewMarkdownFileMemory creates a markdown-backed long-term memory.
func NewMarkdownFileMemory(baseDir string) *MarkdownFileMemory {
	return &MarkdownFileMemory{baseDir: baseDir}
}

func (m *MarkdownFileMemory) userDir(userID string) string {
	return filepath.Join(m.baseDir, userID)
}

func (m *MarkdownFileMemory) Save(ctx context.Context, userID string, entry MemoryEntry) error {
	if entry.ID == "" {
		entry.ID = uuid.NewString()
	}
	if entry.CreatedAt.IsZero() {
		entry.CreatedAt = time.Now()
	}
	entry.UserID = userID

	dir := m.userDir(userID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	name := fmt.Sprintf("%s_%s.md", entry.CreatedAt.Format("2006-01-02T15-04-05"), entry.ID)
	return os.WriteFile(filepath.Join(dir, name), []byte(renderEntry(entry)), 0o644)
}

func (m *MarkdownFileMemory) List(ctx context.Context, userID string) ([]MemoryEntry, error) {
	dir := m.userDir(userID)
	files, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []MemoryEntry
	for _, f := range files {
		if f.IsDir() || !strings.HasSuffix(f.Name(), ".md") || f.Name() == "index.md" {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, f.Name()))
		if err != nil {
			continue
		}
		if e, ok := parseEntry(string(raw)); ok {
			e.UserID = userID
			out = append(out, e)
		}
	}
	return out, nil
}

func (m *MarkdownFileMemory) Search(ctx context.Context, userID, query string, limit int) ([]MemoryEntry, error) {
	entries, err := m.List(ctx, userID)
	if err != nil {
		return nil, err
	}
	return searchEntries(entries, query, limit), nil
}

// searchEntries applies the case-insensitive keyword filter shared by every
// LongTermMemory backend (and the caching wrapper), so search semantics stay
// identical regardless of where the entries came from.
func searchEntries(entries []MemoryEntry, query string, limit int) []MemoryEntry {
	terms := strings.Fields(strings.ToLower(query))
	var matched []MemoryEntry
	for _, e := range entries {
		hay := strings.ToLower(e.Content + " " + strings.Join(e.Tags, " "))
		if len(terms) == 0 || matchesAny(hay, terms) {
			matched = append(matched, e)
		}
		if limit > 0 && len(matched) >= limit {
			break
		}
	}
	return matched
}

func (m *MarkdownFileMemory) Delete(ctx context.Context, userID, entryID string) error {
	dir := m.userDir(userID)
	files, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, f := range files {
		if strings.Contains(f.Name(), entryID) {
			return os.Remove(filepath.Join(dir, f.Name()))
		}
	}
	return nil
}

func matchesAny(hay string, terms []string) bool {
	for _, t := range terms {
		if strings.Contains(hay, t) {
			return true
		}
	}
	return false
}

func renderEntry(e MemoryEntry) string {
	var b strings.Builder
	b.WriteString("---\n")
	fmt.Fprintf(&b, "id: %s\n", e.ID)
	fmt.Fprintf(&b, "tags: %s\n", strings.Join(e.Tags, ", "))
	fmt.Fprintf(&b, "created_at: %s\n", e.CreatedAt.Format(time.RFC3339))
	fmt.Fprintf(&b, "source_session_id: %s\n", e.SourceSessionID)
	b.WriteString("---\n\n")
	b.WriteString(e.Content)
	b.WriteString("\n")
	return b.String()
}

func parseEntry(raw string) (MemoryEntry, bool) {
	if !strings.HasPrefix(raw, "---") {
		return MemoryEntry{Content: strings.TrimSpace(raw)}, true
	}
	rest := strings.TrimPrefix(raw, "---")
	idx := strings.Index(rest, "---")
	if idx < 0 {
		return MemoryEntry{}, false
	}
	header := rest[:idx]
	body := strings.TrimSpace(rest[idx+3:])

	e := MemoryEntry{Content: body}
	for _, line := range strings.Split(header, "\n") {
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		switch k {
		case "id":
			e.ID = v
		case "tags":
			if v != "" {
				for _, t := range strings.Split(v, ",") {
					if tt := strings.TrimSpace(t); tt != "" {
						e.Tags = append(e.Tags, tt)
					}
				}
			}
		case "created_at":
			if ts, err := time.Parse(time.RFC3339, v); err == nil {
				e.CreatedAt = ts
			}
		case "source_session_id":
			e.SourceSessionID = v
		}
	}
	return e, true
}
