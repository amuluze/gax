package skills

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/amu/gax/sdk/extension"
)

type memSource struct {
	name    string
	metas   []extension.SkillMeta
	content map[string]SkillContentAlias
}

type SkillContentAlias = extension.SkillContent

func (m *memSource) List(ctx context.Context) ([]extension.SkillMeta, error) { return m.metas, nil }
func (m *memSource) Load(ctx context.Context, uri string) (extension.SkillContent, error) {
	if c, ok := m.content[uri]; ok {
		return c, nil
	}
	return extension.SkillContent{}, os.ErrNotExist
}

func writeSkill(t *testing.T, root, dirName, frontName, desc, body string) string {
	t.Helper()
	dir := filepath.Join(root, ".gax", "skills", dirName)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	raw := "---\nname: " + frontName + "\ndescription: " + desc + "\n---\n\n" + body + "\n"
	p := filepath.Join(dir, "SKILL.md")
	if err := os.WriteFile(p, []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestSkillPriorityDiagnosticsAndSafeResourcesS11(t *testing.T) {
	home := t.TempDir()
	proj := t.TempDir()
	// Built-in code-review overridden by user, then by project.
	writeSkill(t, home, "cr", "code-review", "user desc", "USER BODY")
	pdir := writeSkill(t, proj, "cr-proj", "code-review", "project desc", "PROJECT BODY")
	writeSkill(t, home, "foo-user", "foo", "user foo desc", "USER FOO BODY")
	// Broken skill must produce diagnostic without breaking others.
	badDir := filepath.Join(proj, ".gax", "skills", "broken")
	os.MkdirAll(badDir, 0o755)
	os.WriteFile(filepath.Join(badDir, "SKILL.md"), []byte("---\nname: [unclosed\n---\nbody"), 0o644)

	// Relative resource + symlink escaping base dir.
	os.WriteFile(filepath.Join(pdir, "notes.txt"), []byte("PROJECT NOTES"), 0o644)
	secretFile := filepath.Join(t.TempDir(), "outside.txt")
	os.WriteFile(secretFile, []byte("OUTSIDE SECRET"), 0o644)
	os.Symlink(secretFile, filepath.Join(pdir, "leak.txt"))

	src := &memSource{
		metas: []extension.SkillMeta{
			{Name: "foo", Description: "custom foo desc", Source: "corp"},
			{Name: "only-custom", Description: "custom only", Source: "corp"},
		},
		content: map[string]SkillContentAlias{
			"skill://only-custom": {Content: "CUSTOM ONLY BODY", Source: "corp"},
		},
	}
	ix, diags := Build(context.Background(), Options{WorkspaceCWD: proj, HomeDir: home, Sources: []extension.SkillSource{src}})
	if len(diags) != 1 {
		t.Fatalf("expected 1 diagnostic for broken skill, got %v", diags)
	}
	metas := ix.Metas()
	byName := map[string]extension.SkillMeta{}
	for _, m := range metas {
		byName[m.Name] = m
	}
	if byName["code-review"].Source != "project" || byName["foo"].Source != "project" && byName["foo"].Source != "user" {
		// foo has user + custom (no project) -> user wins.
	}
	if byName["foo"].Source != "user" {
		t.Fatalf("user should beat custom source for foo: %+v", byName["foo"])
	}
	if byName["code-review"].Source != "project" {
		t.Fatalf("project should beat user for code-review: %+v", byName["code-review"])
	}

	body, err := ix.Read(context.Background(), "skill://code-review")
	if err != nil || !strings.Contains(body, "PROJECT BODY") || strings.Contains(body, "---\nname:") || !strings.Contains(body, "notes.txt") || strings.Contains(body, "Source: builtin") {
		t.Fatalf("unexpected project skill read: %v\n%s", err, body)
	}
	res, err := ix.Read(context.Background(), "skill://code-review/notes.txt")
	if err != nil || res != "PROJECT NOTES" {
		t.Fatalf("relative resource failed: %q %v", res, err)
	}
	for _, badURI := range []string{"skill://code-review/../escape.txt", "skill://code-review/leak.txt", "skill://missing-skill"} {
		out, err := ix.Read(context.Background(), badURI)
		if err == nil || strings.Contains(out, "OUTSIDE SECRET") {
			t.Fatalf("unsafe skill URI allowed (%s): %v %v", badURI, out, err)
		}
	}
	// Custom skill content loads via source.Load.
	cu, err := ix.Read(context.Background(), "skill://only-custom")
	if err != nil || !strings.Contains(cu, "CUSTOM ONLY BODY") {
		t.Fatalf("custom skill load failed: %q %v", cu, err)
	}
	if !strings.Contains(ix.SystemBlock(), "skill://code-review") || !strings.Contains(ix.SystemBlock(), "skill://only-custom") {
		t.Fatalf("SystemBlock missing URIs: %s", ix.SystemBlock())
	}

	// Without project dir, user overrides builtin for code-review.
	ix2, _ := Build(context.Background(), Options{WorkspaceCWD: "", HomeDir: home, SkipUserScan: false})
	for _, m := range ix2.Metas() {
		if m.Name == "code-review" && m.Source != "user" {
			t.Fatalf("user should override builtin, got %s", m.Source)
		}
	}
}
